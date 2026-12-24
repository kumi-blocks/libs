# kumi-events

Eventos da Kumi no padrão do ADR 08 (decisões de implementação no ADR 15): CloudEvents 1.0 em modo binário sobre Kafka/Redpanda (franz-go), relay do outbox, consumidor com inbox, retry e DLQ por grupo, convivência de versões e contrato AsyncAPI 3.0.

Serve os serviços que publicam ou consomem eventos: Kagi, Kanri, Kura, Nagare e Kiroku.

## Objetivo

Um evento sai do outbox e chega ao consumidor do mesmo jeito em todo serviço, com ordem por chave, dedupe, DLQ e contrato AsyncAPI conferido no CI.

## Pacotes

| Pacote | O que faz |
|---|---|
| `cloudevent` | `outbox.Message` ↔ record (`ce_*`, chave `<tenant_id>:<aggregate_id>`), `dataschema` derivado, ator, validação de `type` e `source`, `traceparent`, CloudEvent estruturado para o cliente |
| `relay` | publica o outbox (pelo menos uma vez, ordem por chave), espera pelo broker sem gastar tentativa, quarentena depois de `MaxAttempts` recusas, limpeza das publicadas, métricas, requeue |
| `consumer` | consome em grupo, retry em memória, espera pelo banco (`PatientDeduper`), DLQ em `<grupo>.dlq`, reprocesso por `<grupo>.retry`, `Router` por tipo |
| `inbox` | dedupe durável no Postgres, na mesma transação do efeito; `IsPassing` e `IsUnstorable` separam a falha do banco da falha do dado |
| `catalog` | tipos de evento do produto em Go; uma mensagem por major ativo (180 dias de convivência) |
| `asyncapi` | gera o AsyncAPI do catálogo, confere, aplica as regras, acha quebra, lista tópicos e o catálogo público |
| `auditfact` | contrato do fato de auditoria, `<produto>.audit.v1` (ADR 23) |
| `actorfact` | contrato dos fatos de diretório, `<produto>.actor.v1`: o nome de pessoas e apps, e o esquecimento (ADR 27) |
| `erasure` | remoção dos dados de um tenant encerrado: relatório para o Kanri, loop que simula, escoa, apaga e conta, e teste de que nenhuma tabela ficou sem classe |
| `dlq` | lista, reprocessa e apaga a DLQ de um grupo |

A CLI `cmd/kumi-events` (módulo à parte) expõe `asyncapi`, `dlq` e `outbox requeue`.

## Publicar

O comando grava no outbox, na mesma transação do fato, com o ator do token:

```go
headers, err := cloudevent.BuildHeaders(ctx, cloudevent.Actor{ID: claims.Subject, Type: cloudevent.ActorUser})
if err != nil {
    return err
}
messages, err := events.BuildMessages(clk.Now(), catalog.Fact{
    Aggregate: "hold", Fact: "created", AggregateID: hold.ID, AggregateVersion: hold.Version,
    Headers: headers, Payloads: map[int]any{1: holdV1, 2: holdV2},
})
if err != nil {
    return err
}
return outbox.Write(ctx, tx, messages...)
```

`events` é o `catalog.Catalog` do produto. `BuildMessages` devolve uma mensagem por major ainda publicado: durante a convivência, o `v1` e o `v2` saem juntos, cada um com o seu `id`.

O worker do outbox:

```go
producer, err := relay.NewProducer(brokers)
if err != nil {
    return err
}
defer producer.Close()

buildRelay := func(tenant tenancy.Tenant) (func(context.Context) error, error) {
    r, err := relay.New(relay.NewPostgresSource(db, tenant), producer, relay.Config{Source: "/kura", Logger: logger})
    if err != nil {
        return nil, err
    }
    return r.RelayPending, nil
}
```

`buildRelay` é o `Build` de um loop do supervisor `tenantloop`, da [`kumi-runtime`](../kumi-runtime/README.md), que roda um relay por tenant.

- `relay.NewProducer` liga `acks=all` e idempotência. Um registro sem resposta falha em 8s e é publicado de novo depois; a inbox descarta o repetido.
- O `type` precisa ser `<produto>.<agregado>.<fato>.v<N>` do produto do `source` (`/kura`); fora disso a linha falha e entra em quarentena.
- **O broker fora do ar não gasta tentativa.** Sem conexão, sem líder, sem réplicas, com timeout ou com throttling (`relay.IsPassing`), a mensagem fica no outbox como está e o relay tenta de novo em 1s, 2s, 4s, 8s e daí a cada 10s, sem limite. Se só algumas partições falham, só as chaves delas esperam, em ordem; as outras continuam saindo. `RelayPending` devolve `relay.ErrBrokerUnavailable` em cada tentativa.
- Uma recusa da mensagem ou do tópico (grande demais, tópico que não existe ou sem permissão) e um erro desconhecido gastam tentativa. Depois de `MaxAttempts` (padrão 20) a linha fica em quarentena e libera a chave. Volta com `kumi-events outbox requeue`.
- As linhas publicadas há mais de `Retention` (padrão 7 dias) são apagadas pelo relay, em lotes, numa transação própria depois da que publica. Uma limpeza que falha fica no log e espera o próximo intervalo, sem segurar a publicação. Ela precisa do índice `outbox_published_idx` do `kumi-store/go/outbox/schema.sql`.
- Métricas, que `relay.New` registra sozinho no `MeterProvider` global:

  | Métrica | O que diz |
  |---|---|
  | `kumi.outbox.waiting` | outboxes com mensagens à espera do broker |
  | `kumi.outbox.failures` | tentativas gastas com mensagens recusadas |
  | `kumi.outbox.quarantined`, `kumi.outbox.quarantined.total` | mensagens em quarentena agora e no total |
  | `kumi.outbox.pending`, `kumi.outbox.oldest_pending` | fila e idade da mais antiga |
  | `kumi.outbox.publish.duration` | duração da publicação |
  | `kumi.outbox.slot_wait.duration` | espera do relay por uma das 5 vagas do processo |

- Um advisory lock por schema e tenant deixa só uma réplica publicar o outbox de um tenant por vez, o que mantém a ordem por chave. Um tenant lento não para os outros.
- Um processo publica no máximo 5 lotes ao mesmo tempo, porque cada lote segura uma conexão do banco enquanto espera o broker. Os outros esperam a vez, em ordem de chegada. **Limite conhecido:** com 5 ou mais tenants lentos ao mesmo tempo, os outros atrasam. Se `kumi.outbox.slot_wait.duration` subir, é isso; resolver de vez pede publicar sem segurar conexão e transação.
- No shutdown, o lote em andamento termina em até `DrainTimeout` (padrão 15s), abaixo do `SHUTDOWN_TIMEOUT` do kumi-runtime (25s).

## Consumir

```go
router, err := consumer.NewRouter(map[string]consumer.Handler{
    "kura.hold.created.v1": projector.ApplyHoldCreated,
}, logger)
if err != nil {
    return err
}
c, err := consumer.New(consumer.Config{Name: "kura-projector", Brokers: brokers, Topics: topics, Tenants: resolver},
    consumer.NewPatientDeduper(inbox.New(db), inbox.IsPassing, logger), router.HandleEvent)
if err != nil {
    return err
}
a.AddWorker(c)
```

- O grupo `kura-projector` assina os `Topics` e `kura-projector.retry`.
- O handler grava com a transação de `inbox.TxFromContext(ctx)`: o efeito e a linha da inbox fazem commit juntos.
- Falha: 5 tentativas em memória, bloqueando a partição (mantém a ordem por agregado). Depois disso, com `consumer.MarkPermanent(err)` ou com tenant desconhecido, o evento vai para `kura-projector.dlq`.
- **O banco fora do ar não gasta tentativa.** Com o `PatientDeduper`, uma falha passageira (`inbox.IsPassing`: conexão, timeout, serialização, disco cheio, failover, migração que falta) segura o evento e tenta de novo de 200ms a 10s, até o banco voltar ou o processo parar. O dado que o Postgres recusa e o erro desconhecido seguem o limite de 5 tentativas.
  - Enquanto espera, o grupo não rebalanceia. Se outra réplica entra, o broker tira esta do grupo depois do `RebalanceTimeout` (60s no franz-go) e passa as partições; o commit dela é recusado e ela volta ao grupo. As duas podem processar o mesmo evento, por isso o efeito precisa da inbox ou ser idempotente.
  - No shutdown a espera termina na hora e o offset não avança.
  - O consumidor não mexe nas probes. O serviço com o Postgres no `/readyz` sai do balanceamento pela checagem dele; não ponha o banco no `/healthz`, ou o pod reinicia à toa.
- O `Router` ignora tipos que não conhece, então um `v2` no mesmo tópico não quebra quem lê o `v1`.
- **Extensão desligada (ADR 41):** `Config.Admit` decide pelos cabeçalhos se o grupo trata a mensagem, antes de span, parse, retry e deduplicação. A recusada só avança o offset e soma em `kumi.events.refused`, com a `Config.Extension` no atributo `kumi.extension`. `Config.WaitReady` segura o consumidor fora do grupo até o registro de tenants ter a primeira carga:

  ```go
  consumer.Config{
      // ...
      Extension: "kiroku",
      WaitReady: feed.WaitLoaded,
      Admit: func(record *kgo.Record) bool {
          e := cloudevent.ReadEnvelope(record)
          return e.ByOperator || reg.Admits(e.TenantID, "kiroku", e.Time)
      },
  }
  ```

  Decida por `Envelope.Type`, nunca por `record.Topic`: um replay chega pelo `<grupo>.retry`. Um consumidor de tópico sem CloudEvents soma na mesma métrica com `consumer.CountRefused`.
- O fato de auditoria com `Operator` leva o cabeçalho `kumi_operator: true` (`auditfact.BuildMessage`), por onde o Kiroku registra o ato de um operador da Kumi mesmo com a trilha do tenant desligada.
- O DDL da inbox está em `inbox.Schema` (`inbox/schema.sql`); o produto copia para as migrações. O produto apaga as linhas velhas de cada tenant com `inbox.DeleteProcessedBefore`, que recusa guardar menos de 60 dias (`inbox.MinRetention`): 7 do tópico, 30 da DLQ, até 14 do `<grupo>.retry` e a folga do Kafka, que apaga por segmento.

- **DLQ num tópico sem CloudEvents:** `consumer.NewDeadLetterWriter(grupo, client, logger).Write(ctx, record, causa, tentativas)` grava em `<grupo>.dlq` como o `Consumer` faz, e só volta quando gravou: a posição do original só avança depois.
- Uma mensagem que não cabe na DLQ entra sem o conteúdo, com `kumi_dlq_value_omitted` e a origem (`kumi_dlq_topic`, `kumi_dlq_partition`, `kumi_dlq_offset`). O `replay` a pula.
- Métricas, por `messaging.consumer.group.name`: `kumi.events.waiting` (eventos à espera do banco agora), `kumi.events.failures` (tentativas gastas; um consumidor próprio soma com `consumer.CountFailure`) e `kumi.events.dead_letters`. O log traz a origem e a causa (até 2 KiB), nunca a mensagem.

## DLQ

```bash
KAFKA_BROKERS=localhost:9092 kumi-events dlq list -group kura-projector
```

```bash
KAFKA_BROKERS=localhost:9092 kumi-events dlq replay -group kura-projector -event-id 0190...
```

```bash
KAFKA_BROKERS=localhost:9092 kumi-events dlq purge -group kura-projector
```

O replay republica em `<grupo>.retry`, que só aquele grupo lê. A inbox descarta o que já foi aplicado. Se falhar de novo, a nova entrada da DLQ mantém o tópico de origem e conta os replays.

## Contrato AsyncAPI

O catálogo Go é a fonte. Um teste do produto gera o AsyncAPI a partir do catálogo e do OpenAPI e confere o arquivo gravado:

```go
func TestEventsContractIsUpToDate(t *testing.T) {
    doc, err := asyncapi.Build(events.Catalog, openapiYAML, time.Now())
    if err != nil {
        t.Fatal(err)
    }
    if err := asyncapi.Verify("api/asyncapi/kura-events.v1.yaml", doc); err != nil {
        t.Fatal(err)
    }
}
```

O payload de cada tipo é o componente do OpenAPI com o mesmo nome, copiado para dentro do AsyncAPI (sem `$ref` externo).

No CI:

```bash
kumi-events asyncapi lint api/asyncapi/kura-events.v1.yaml
```

```bash
kumi-events asyncapi diff base/kura-events.v1.yaml api/asyncapi/kura-events.v1.yaml
```

O `diff` reprova, dentro do mesmo tipo: campo obrigatório novo ou removido, tipo ou `format` trocado, valor de `enum` removido, valor novo em `enum` sem `x-kumi-open-enum: true`, tópico trocado e tipo removido antes do fim da janela.

Para o chart e o Nagare:

```bash
kumi-events asyncapi topics kura-events.v1.yaml nagare-events.v1.yaml
```

```bash
kumi-events asyncapi catalog kura-events.v1.yaml
```

## Nomes de pessoas e apps (`actorfact`, ADR 27)

O provedor de identidade publica o nome de cada ator em `<produto>.actor.v1`, compactado, com a chave `<tenant_id>:<actor_id>`. O Kiroku lê e mostra o nome na trilha.

| Fato | Quando publicar | Função |
|---|---|---|
| `<produto>.actor.labeled.v1` | Pessoa ou app criado ou renomeado, e na carga dos que já existem | `BuildLabeled`, no outbox |
| `<produto>.actor.forgotten.v1` | Pessoa apagada | `BuildForgotten`, no outbox |
| `<produto>.actor.removed.v1`, valor nulo | Remoção do tenant inteiro (ADR 44) | `BuildTombstone`, direto pelo producer |

- `actor_id` é o que os fatos e os acessos do ator levam: o `sub` da pessoa, o `client_id` do app. O nome é o de exibição, nunca e-mail.
- **Ordem:** entre dois nomes, vence o `occurred_at` mais novo. Grave o fato na transação que segura a linha do ator, também na carga.
- **O esquecimento é definitivo.** Ele vence qualquer nome, antes ou depois dele, então um `actor_id` esquecido não volta a ser usado. O fato fica no tópico, sem nome, e quem reler do começo esquece de novo.
- **O tombstone não passa pelo outbox**, que não guarda valor nulo. Mande um por chave do tenant ainda no tópico, inclusive a dos esquecidos. Repetir não muda nada.
- Crie o tópico com `BuildTopicSettings`. O `max.compaction.lag.ms` de um dia limita quanto tempo um nome trocado ou esquecido continua no Kafka.
- Os casos de `conformance/actor.yaml` valem para qualquer linguagem.

## Remoção dos dados de um tenant (`erasure`, ADR 44)

O serviço declara a classe de toda tabela com `tenant_id`, e o `Runner` faz o resto a partir das ordens do registro de tenants:

```go
classes := []erasure.Class{
    exportObjects, // objetos do bucket antes das linhas que apontam para eles
    erasure.EraseTables(db, "simulations", "simulation_results", "simulations"), // filhas antes das mães
    erasure.RetainTables(db, "decisions", "legal_hold", "decisions", "reviews"),
    erasure.EraseOutbox(db),
}
runner, err := erasure.NewRunner(erasure.Config{
    Product: "mamori", Orders: reg, Platform: reg.FindPlatformTenant, WaitLoaded: feed.WaitLoaded, DB: db, Classes: classes, Logger: logger,
})
a.AddWorker(runner)
```

- `erasure.Schema` é a tabela `tenant_erasures`, que vai na migração do serviço, e `erasure.BuildTopicConfig(produto)` é o tópico. O papel de `DB` precisa de `DELETE` nas tabelas apagadas.
- **O relatório sai pelo outbox do tenant da plataforma**, porque o do tenant apagado vai embora. O serviço precisa rodar o relay também para ele.
- **Nada é apagado** se o tenant não está `closed`, se é o da plataforma, se este serviço não simulou esta mesma ordem há 72 horas ou mais, ou se o registro está velho. A ordem é relida antes de cada lote: uma pausa para o próximo.
- **Uma réplica apaga por vez**, com um prazo renovado em `tenant_erasures`. Não há cursor: o progresso é o que ainda existe, e repetir continua de onde parou.
- Cada lote (`Batch`, 1.000) é uma transação curta no tenant, com RLS e `tenant_id` no `DELETE` e limite de 30 s. Depois de cada um, o `Runner` descansa 99 vezes o que o lote levou, no mínimo `Pause` (100 ms) e no máximo 30 s. A remoção ocupa o banco 1% do tempo, para não aparecer no p99 dos outros tenants, e fica mais lenta quando ele está ocupado. Um lote de 10 ms dá cerca de 1.000 linhas por segundo, e um de 20 ms, 500: 10 milhões de linhas levam de 3 a 6 horas.
- `Block` diz o que falta para uma classe terminar. As outras classes seguem. `EraseOutbox` espera o que não foi publicado, inclusive em quarentena.
- `EraseTables` pede um índice que comece por `tenant_id`, ou uma tabela pequena. Sem ele, cada lote lê as linhas de todos os tenants. Uma tabela grande sem esse índice sai pela mãe dela, numa classe própria com `erasure.RunBatch`.
- Uma classe própria (`Count`, `Erase`) serve ao que não é tabela comum: objetos, `purge_entries`, o schema `casdoor`.
- `erasure.CheckTables`, num teste de integração depois das migrações, falha se uma tabela não tem classe ou tem duas.

## Limites e garantias

- Pelo menos uma vez: o mesmo `ce_id` pode chegar mais de uma vez; a inbox deduplica por grupo.
- `created_at` não é ordem de commit: o relay reordena por `aggregate_version` dentro do lote, e o consumidor ainda checa a versão.
- Uma linha em quarentena deixa as seguintes da mesma chave passarem.
- Os tópicos `<grupo>.retry` e `<grupo>.dlq` precisam existir quando o broker não cria tópicos sozinho; `asyncapi topics` os lista.
- O relay ainda roda por tenant; o laço por banco espera o outbox virar uma tabela por banco (ADR 07).

## Testes

`make test` (unitários, `-race`) e `make test-integration` (Redpanda e Postgres via testcontainers).

O módulo é `github.com/kumi-blocks/libs/kumi-events/go`. Um serviço o usa por `replace` para um checkout do `libs` ao lado dele, e os módulos irmãos deste repositório se acham do mesmo jeito. O [README da raiz](../README.md) explica os módulos e as versões.

## ADRs

- [08: Eventos internos e streaming de eventos para o cliente](https://github.com/kumi-blocks/architecture/blob/develop/adr/08-eventos-e-streaming.md)
- [15: Como a `kumi-events` implementa o ADR 08](https://github.com/kumi-blocks/architecture/blob/develop/adr/15-kumi-events-implementacao-do-08.md)
- [25: Correções do Kiroku: revogação, ator de app, produto contratado e rota](https://github.com/kumi-blocks/architecture/blob/develop/adr/25-correcoes-do-kiroku-revogacao-ator-de-app-produto-contratado.md)
- [41: Nagare e Kiroku são extensões que o cliente liga e desliga](https://github.com/kumi-blocks/architecture/blob/develop/adr/41-nagare-e-kiroku-sao-extensoes.md)
- [44: Remoção dos dados de um tenant encerrado](https://github.com/kumi-blocks/architecture/blob/develop/adr/44-remocao-dos-dados-de-um-tenant-encerrado.md)
