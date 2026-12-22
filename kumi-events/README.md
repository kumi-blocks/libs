# kumi-events

Eventos da Kumi no padrão do ADR 08 (decisões de implementação no ADR 15): CloudEvents 1.0 em modo binário sobre Kafka/Redpanda (franz-go), relay do outbox, consumidor com inbox, retry e DLQ por grupo, convivência de versões e contrato AsyncAPI 3.0.

Serve os serviços que publicam ou consomem eventos: Kagi, Kanri, Kura, Nagare e Kiroku.

## Objetivo

Um evento sai do outbox e chega ao consumidor do mesmo jeito em todo serviço, com ordem por chave, dedupe, DLQ e contrato AsyncAPI conferido no CI.

## Pacotes

| Pacote | O que faz |
|---|---|
| `cloudevent` | `outbox.Message` ↔ record (`ce_*`, chave `<tenant_id>:<aggregate_id>`), `dataschema` derivado, ator, validação de `type` e `source`, `traceparent`, CloudEvent estruturado para o cliente |
| `relay` | publica o outbox (pelo menos uma vez, ordem por chave), quarentena depois de `MaxAttempts`, limpeza das publicadas, métricas, requeue |
| `consumer` | consome em grupo, retry em memória, DLQ em `<grupo>.dlq`, reprocesso por `<grupo>.retry`, `Router` por tipo |
| `inbox` | dedupe durável no Postgres, na mesma transação do efeito |
| `catalog` | tipos de evento do produto em Go; uma mensagem por major ativo (180 dias de convivência) |
| `asyncapi` | gera o AsyncAPI do catálogo, confere, aplica as regras, acha quebra, lista tópicos e o catálogo público |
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

if _, err := relay.RegisterMetrics(); err != nil {
    return err
}
for _, tenant := range resolver.ListTenants() {
    r, err := relay.New(relay.NewPostgresSource(db, tenant), producer, relay.Config{Source: "/kura", Logger: logger})
    if err != nil {
        return err
    }
    a.AddWorker(app.NewPollingLoop("outbox-relay-"+tenant.Resources.Schema, time.Second, logger, r.RelayPending))
}
```

- `relay.NewProducer` liga `acks=all` e idempotência.
- O `type` precisa ser `<produto>.<agregado>.<fato>.v<N>` do produto do `source` (`/kura`); fora disso a linha falha e entra em quarentena.
- Depois de `MaxAttempts` falhas (padrão 20) a linha fica em quarentena e libera a chave. Volta com `kumi-events outbox requeue`.
- As linhas publicadas há mais de `Retention` (padrão 7 dias) são apagadas pelo relay, em lotes.
- Métricas: `kumi.outbox.pending`, `kumi.outbox.oldest_pending`, `kumi.outbox.quarantined`, `kumi.outbox.publish.duration`, `kumi.outbox.quarantined.total`.
- Um advisory lock deixa só uma réplica publicar cada outbox por vez.
- No shutdown, o lote em andamento termina em até `DrainTimeout` (padrão 15s), abaixo do `SHUTDOWN_TIMEOUT` do kumi-runtime (25s).

## Consumir

```go
router, err := consumer.NewRouter(map[string]consumer.Handler{
    "kura.hold.created.v1": projector.ApplyHoldCreated,
}, logger)
if err != nil {
    return err
}
c, err := consumer.New(consumer.Config{Name: "kura-projector", Brokers: brokers, Topics: topics, Tenants: resolver}, inbox.New(db), router.HandleEvent)
if err != nil {
    return err
}
a.AddWorker(c)
```

- O grupo `kura-projector` assina os `Topics` e `kura-projector.retry`.
- O handler grava com a transação de `inbox.TxFromContext(ctx)`: o efeito e a linha da inbox fazem commit juntos.
- Falha: 5 tentativas em memória, bloqueando a partição (mantém a ordem por agregado). Depois disso, com `consumer.MarkPermanent(err)` ou com tenant desconhecido, o evento vai para `kura-projector.dlq`.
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
- O DDL da inbox está em `inbox.Schema` (`inbox/schema.sql`); o produto copia para as migrações. Guarde ao menos 30 dias (`inbox.MinRetention`).

- **DLQ num tópico sem CloudEvents:** `consumer.NewDeadLetterWriter(grupo, client, logger).Write(ctx, record, causa, tentativas)` grava em `<grupo>.dlq` como o `Consumer` faz, e só volta quando gravou: a posição do original só avança depois.
- Uma mensagem que não cabe na DLQ entra sem o conteúdo, com `kumi_dlq_value_omitted` e a origem (`kumi_dlq_topic`, `kumi_dlq_partition`, `kumi_dlq_offset`). O `replay` a pula.
- Métrica: `kumi.events.dead_letters`, por `messaging.consumer.group.name`. O log traz a origem e a causa (até 2 KiB), nunca a mensagem.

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
