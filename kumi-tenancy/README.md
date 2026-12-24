# kumi-tenancy

Contexto de tenant da Kumi: resolve o tenant a partir do claim `tid` de um JWT já verificado e coloca no `context.Context` o `Tenant` (`ID`, e o `Kind`, o `Status` e o `Entitlement` que o registro admitiu). Onde ficam os dados não é do tenant: é do produto, que isola por RLS num schema só (ADR 07 e 21). Os casos em `conformance/` são dados, independentes da linguagem.

Serve todos os serviços da Kumi e o `tools`: é a peça que diz qual tenant faz a requisição e se ele pode operar.

## Objetivo

O tenant vem só do token verificado, e o estado dele vem do registro que o Kanri publica, sem chamada síncrona ao Kanri.

## Uso

```go
handler := tenancy.NewMiddleware(gate, readVerifiedTID, logger)(router)
```

- `readVerifiedTID` é um `tenancy.TIDFunc`: recebe só o contexto e devolve o `tid` que a autenticação verificou. O tenant nunca vem de header, path ou body. Sem `tid` ou com tenant não admitido, a resposta é `401 KUMI-0013`.
- Na requisição, o resolver é o `registry.Gate` (abaixo).
- Dentro do serviço, `tenancy.Require(ctx)` devolve o tenant ou `KUMI-0013`.
- O trabalho que se repete por tenant usa o supervisor da [`kumi-runtime`](../kumi-runtime/README.md) (`tenantloop`), que lê `registry.Registry.ListTenants()` (todos os estados) e põe o tenant no contexto.
- Eventos: `InjectEventTenant` grava a extensão CloudEvents `tenantid`; no consumidor, `RestoreEventContext` com `tenancy.IDResolver` devolve o contexto com o tenant do envelope, sem consulta. Só use com eventos de produtores internos e confiáveis.

## Registro de tenants (`github.com/kumi-blocks/libs/kumi-tenancy/go/registry`, ADR 09 e 13)

O estado de cada tenant em memória, alimentado pelo Kanri (`kanri.tenant.v1`) no SaaS ou por um arquivo no BYOC. O produto decide por requisição sem chamar o Kanri.

```go
reg := registry.New()
feed, err := registry.NewFeed(cfg.Registry, reg, cfg.KafkaBrokers, logger) // TENANCY_FEED=kafka|file
gate, err := registry.NewGate(reg, "kura") // ou NewExtensionGate(reg, "nagare")
authenticate := auth.NewMiddleware(verifier, policy, gate, logger)
app.AddAPI(feed) // ou AddWorker num processo só de workers
app.AddReadinessCheck("tenant-registry", feed.Ready)
```

| Variável | Padrão | Uso |
|---|---|---|
| `TENANCY_FEED` | — | `kafka` ou `file`; obrigatório (ADR 21) |
| `TENANCY_PRODUCT` | — | produto do serviço; o Kura e o Nagare fixam no código |
| `TENANCY_FEED_TOPIC` | `kanri.tenant.v1` | tópico compactado, 1 partição |
| `TENANCY_FEED_BROKERS` | `KAFKA_BROKERS` | brokers do tópico |
| `TENANCY_FEED_FILE` | `/etc/kumi/tenancy/tenants.json` | arquivo do BYOC |
| `TENANCY_FEED_RELOAD_EVERY` | `60s` | releitura do arquivo |
| `TENANCY_FEED_STALE_AFTER` | `90s` | idade do último batimento (ou leitura boa) a partir da qual o feed avisa |

- **Registro (`Record`):** o corpo do evento do `09` seção 4.2. Versão menor ou igual à que o registro tem é ignorada; valor nulo (tombstone) tira o tenant. `kind` é `saas`, `byoc` ou `platform` (ausente vale `saas`; outro valor é inválido) e chega em `ListTenants`: quem abre trabalho por tenant pula os tipos que não são seus.
- **Admissão (`Gate`):** tenant desconhecido, `provisioning`, `suspended` ou `closed` → 401 `KUMI-0013`; produto fora do mapa → 403 `KUMI-0003`; `usage_blocked` → 403 `KUMI-0016`. Devolve o `Tenant` com `Status` e `Entitlement` (`rate`, `resource_limits`, `usage_blocked`). Use só na requisição HTTP: os consumidores de eventos usam o `tenancy.IDResolver`. O `NewExtensionGate` e o `NewExtensionReadGate` estão em "Extensões".
- **Kafka (`KafkaFeed`):** lê do offset 0 sem grupo; fica pronto ao chegar no fim que o tópico tinha na partida (tópico vazio: pronto na hora; tópico ausente ou broker fora: não pronto). Confere na partida que o tópico é `cleanup.policy=compact` com 1 partição e, se não for, para o produto. A cada batimento (`_checkpoint`) compara `tenants` e `digest`; se não bater, relê o tópico até o batimento num registro novo e troca de uma vez; se ainda não bater, segue com o que leu e conta em `kumi.tenancy.digest_mismatch`.
- **Arquivo (`FileFeed`):** lista JSON de `Record`. Sem arquivo bom na partida, o produto não sobe; arquivo ruim depois mantém o último bom. `NewFeed(..., registry.WithFileVerifier(checker.VerifyRegistry))` confere os bytes do arquivo contra a licença antes de interpretá-los, na partida e em cada releitura (ADR 39); o feed do Kafka ignora a opção.
- **Escrita do arquivo:** só `registry.EncodeFile(records)` escreve um `tenants.json`, porque a licença guarda o hash dos bytes. Os mesmos registros dão sempre os mesmos bytes: tenants por id, chaves dos mapas em ordem, datas em UTC, limites vazios como `{}`, indentação de 2 e uma quebra de linha no fim. O arquivo nunca leva `kind`, e um registro `byoc` ou `platform` é recusado. `ParseFile` lê os bytes, `ReadFile` lê o caminho.
- **Primeira carga:** `feed.WaitLoaded(ctx)` bloqueia até o registro ter a primeira carga inteira. Passe-o ao `WaitReady` do consumidor da `kumi-events`: antes da carga, todo tenant é desconhecido.
- **Frescor:** a idade conta do `published_at` do último batimento que bateu (não da hora em que foi lido, senão um consumidor atrasado pareceria em dia) ou da última leitura boa do arquivo. Passado `TENANCY_FEED_STALE_AFTER`, um `WARN`. A prontidão não cai: o produto segue com o último estado (`09` seção 4.5), e só o `Admits` para de recusar.
- **Métricas:** `kumi.tenancy.feed_age_seconds`, `kumi.tenancy.tenants`, `kumi.tenancy.digest_mismatch`.
- **Digest:** XOR dos 8 primeiros bytes de `sha256(tid ‖ version)` (16 bytes do UUID, versão em 8 bytes big-endian), em hex. `registry.HashVersion` e `FormatDigest` são o que o Kanri usa para publicar. Casos em `conformance/registry.yaml`.

### Extensões (ADR 41)

`Record.Extensions` traz, por extensão, os limites e os períodos em que ela esteve ligada (`windows`, com `from` incluído e `to` excluído; sem `to`, a janela está aberta) ou `always_on` onde não há chave. Bloco ausente é o formato antigo, com a extensão em `products`; bloco presente sem a extensão quer dizer desligada.

| Pergunta | Chame | Formato antigo |
|---|---|---|
| O evento é da extensão? | `reg.Admits(tid, "kiroku", ceTime)` | sim |
| A requisição passa? | `registry.NewExtensionGate(reg, "nagare")`: desligada → 403 `KUMI-0018` | vale `products` |
| A leitura do que já foi gravado passa? | `registry.NewExtensionReadGate(reg, "kiroku")`: não olha a chave | vale `products` |
| Abro os loops do tenant agora? | `rec.IsExtensionOn("nagare", agora)` | vale `products` |
| Em que período caiu o evento? | `rec.Extensions["kiroku"].FindWindow(ceTime)` | sem janela |

- **Na dúvida, `Admits` aceita:** tenant desconhecido, registro velho ou ainda sem nenhum batimento, bloco ausente ou evento sem hora. O erro custa trabalho, não dado. Os outros três seguem o último estado conhecido, mesmo velho.
- Uma chave vale 2 minutos depois do pedido, então a última janela pode estar no futuro, e nenhum evento chega no instante da virada: os loops perguntam de novo a cada volta do supervisor.

### Remoção dos dados (ADR 44)

`Record.Erasure` é a ordem do Kanri para apagar um tenant encerrado: `id` e `mode`. Só vale com `status` `closed`, nunca no tenant da plataforma nem num `tenants.json`; um registro que quebra isso é inválido, e o produto fica com o anterior.

| `mode` | O que acontece | Eventos do tenant |
|---|---|---|
| `simulate` | conta o que sairia | entram |
| `drain` | para o que cria dado e termina de publicar | entram |
| `erase` | apaga | recusados |
| `paused` | parou depois de começar a apagar | recusados |
| `verify` | conta de novo depois da quarentena | recusados |

- De `erase` em diante, `Admits` recusa mesmo com o registro velho. Um consumidor que tem exceções ao `Admits` pergunta `reg.IsEntryClosed(tid)` antes delas.
- `ListTenants` traz o `mode` em `Tenant.Erasure`, e `ListErasures` lista as ordens, da mais antiga para a mais nova. Quem executa é o pacote `erasure` da [`kumi-events`](../kumi-events/README.md).

Integração: `make test-integration` sobe um Redpanda e cobre carga e prontidão, suspensão, reativação, encerramento, tombstone, perda do tópico, digest que não bate e tópico mal configurado.

## Testar

Dentro desta pasta:

```bash
make test
make lint
make test-integration   # Redpanda por Testcontainers
```

O módulo é `github.com/kumi-blocks/libs/kumi-tenancy/go`. Um serviço o usa por `replace` para um checkout do `libs` ao lado dele, e os módulos irmãos deste repositório se acham do mesmo jeito. O [README da raiz](../README.md) explica os módulos e as versões.

## ADRs

- [02: Validação única, quem valida o quê no controle de acesso](https://github.com/kumi-blocks/architecture/blob/develop/adr/02-validacao-unica.md)
- [09: O plano de controle](https://github.com/kumi-blocks/architecture/blob/develop/adr/09-plano-de-controle.md)
- [13: Kanri e o registro de tenants nos produtos](https://github.com/kumi-blocks/architecture/blob/develop/adr/13-kanri-e-registro-de-tenants.md)
- [21: Fim do Hashira, tenants pelo Kanri e dados por RLS nos produtos](https://github.com/kumi-blocks/architecture/blob/develop/adr/21-fim-do-hashira-tenants-pelo-kanri-e-rls-nos-produtos.md)
- [22: Chave de assinatura da licença e pacote do BYOC](https://github.com/kumi-blocks/architecture/blob/develop/adr/22-chave-da-licenca-e-pacote-do-byoc.md)
- [39: Licença emitida, renovada e guardada pelo Kanri](https://github.com/kumi-blocks/architecture/blob/develop/adr/39-licenca-emitida-e-guardada-pelo-kanri.md)
- [41: Nagare e Kiroku são extensões que o cliente liga e desliga](https://github.com/kumi-blocks/architecture/blob/develop/adr/41-nagare-e-kiroku-sao-extensoes.md)
- [44: Remoção dos dados de um tenant encerrado](https://github.com/kumi-blocks/architecture/blob/develop/adr/44-remocao-dos-dados-de-um-tenant-encerrado.md)
