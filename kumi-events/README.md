# kumi-events

CloudEvents 1.0 em modo binário sobre Kafka/Redpanda (franz-go), relay do outbox e consumer com dedup.

| Pacote | O que faz |
|---|---|
| `cloudevent` | `outbox.Message` ↔ record (`ce_*`, `content-type`, chave `<tenant_id>:<aggregate_id>`) e `traceparent` |
| `relay` | publica o outbox (at-least-once, ordem por chave) |
| `consumer` | consome com dedup por `ce-id`, retry com backoff, DLQ em `<topic>.dlq` e commit após o efeito |

## Outbox worker

```go
producer, err := relay.NewProducer(brokers)
if err != nil {
    return err
}
defer producer.Close()

for _, tenant := range resolver.ListTenants() {
    r, err := relay.New(relay.NewPostgresSource(db, tenant), producer, relay.Config{Source: "kumi/core-kura", Logger: logger})
    if err != nil {
        return err
    }
    a.AddWorker(app.NewPollingLoop("outbox-relay-"+tenant.Resources.Schema, time.Second, logger, r.RelayPending))
}
```

`db` é o `*postgres.DB` do kumi-store. Cada relay lê o outbox de um tenant, no schema e no RLS dele. Várias réplicas podem rodar: um advisory lock deixa só uma publicar cada outbox por vez.

No shutdown, quando o `ctx` do `RelayPending` é cancelado, o relay não começa lote novo. O lote em andamento continua num contexto próprio por até `Config.DrainTimeout` (padrão 15s): termina de publicar, marca publicado e faz commit, sem log de erro. Mantenha `DrainTimeout` abaixo de `SHUTDOWN_TIMEOUT` do kumi-runtime (padrão 25s).

Para o trace continuar do comando até o consumer, o comando grava `cloudevent.BuildTraceHeaders(ctx)` em `outbox.Message.Headers`.

## Consumer

```go
c, err := consumer.New(consumer.Config{Name: "kura-projector", Brokers: brokers, Topics: topics, Tenants: resolver}, deduper, handler)
if err != nil {
    return err
}
a.AddWorker(c)
```

O `ctx` do handler já traz o tenant do evento. `consumer.MarkPermanent(err)` manda direto para a DLQ. Um `Deduper` durável grava o `ce-id` na mesma transação do efeito e entrega essa transação pelo `ctx`; `MemoryDeduper` é só para testes.

## Limites e garantias

- Entrega at-least-once: o broker pode receber um evento mais de uma vez; o consumer deduplica por `ce-id`.
- Se o `DrainTimeout` estourar no shutdown, a transação do lote é desfeita e as mensagens voltam para pendente sem `MarkFailed` (`attempts` não aumenta), com um log `warn`. O que já foi publicado desse lote sai de novo na próxima subida.
- Uma mensagem que nunca publica segura as próximas da mesma chave.
- `created_at` não é ordem de commit: o relay reordena por `aggregate_version` dentro do lote, e o projetor ainda precisa checar a versão.
- O tópico `<topic>.dlq` precisa existir (ou o broker precisa de auto create); sem ele, a partição fica parada.

## Java (`kumi-events-spring-boot-starter`)

Starter em `java/`, mesmo contrato da versão Go. O formato do record é verificado pelos dois lados em `conformance/record.yaml`.

| Bean | Quando | O que faz |
|---|---|---|
| `PostgresEventDeduper` (`IEventDeduper`) | sempre | grava `(tenant, consumer, ce_id)` em `inbox` na mesma transação do efeito |
| `kumiEventProducer` | `kumi.events.brokers` | `KafkaProducer` de bytes (`acks=all`, idempotente) |
| `OutboxRelayService` | brokers e `kumi.events.source` | `relayBatch`/`relayPending(tenant)`: advisory lock por outbox, publica em ordem por chave e marca publicado ou falho |
| `OutboxRelayWorker` | relay e `kumi.worker.enabled` (padrão `true`) | `SmartLifecycle` que roda o relay para cada tenant do `IRelayTenantSource`; `runOnce()` faz uma passada |
| `EventConsumerFactory` | brokers | `createConsumer(EventConsumerConfig, IEventHandler)` devolve um `KafkaEventConsumer` (`SmartLifecycle`) |

```java
@Bean
KafkaEventConsumer projector(EventConsumerFactory factory, ProjectionHandler handler) {
    return factory.createConsumer(EventConsumerConfig.builder().name("kagi-projector").topics(List.of("kura.accounts")).build(), handler);
}
```

O handler roda com o tenant do `ce_tenantid` no `TenantContext` e dentro da transação do dedup. `PermanentEventException` manda direto para `<topic>.dlq`. Uma exceção do handler segue sempre a política de retry e DLQ do `EventConsumerConfig`; ela nunca recria o cliente.

O `KafkaEventConsumer` se recupera sozinho (ADR-0023):

- **Sem progresso:** a cada `min(stallTimeout / 4, 30s)` ele compara a posição de cada partição com o fim. Se há lag e nenhuma posição andou por `stallTimeout` (padrão 2 min, `EventConsumerConfig.stallTimeout`), ele fecha o `KafkaConsumer` e cria outro.
- **Falha do cliente** (exceção do `poll`, `seek` ou da leitura de offsets): fecha, espera um backoff exponencial de 5s até 60s, que volta a 5s depois de progresso, e cria outro.
- O `close` tem timeout (10s); um cliente que não fecha é abandonado e a recriação segue.
- Cada recriação loga `ERROR` com `[c=KafkaEventConsumer][m=recreateClient]`, `name`, `reason` (`stalled` ou `client_failure`), `attempt` (desde o último progresso), `recreations` (total do processo) e `lag`. Nada se perde: a posição nova vem do offset commitado, e o reprocessado cai no dedup da `inbox`.

Com `kumi.worker.enabled=false` (modo `api` do kumi-runtime) o relay não existe e os consumers não sobem sozinhos.

| Propriedade | Padrão |
|---|---|
| `kumi.events.brokers` | - |
| `kumi.events.source` | - |
| `kumi.events.relay.batch-size` | `100` |
| `kumi.events.relay.publish-timeout` | `10s` |
| `kumi.events.relay.drain-timeout` | `15s` |
| `kumi.events.relay.poll-interval` | `1s` |

O DDL da `inbox` está em `kumi/events/inbox/schema.sql`. Diferenças para o Go: sem OpenTelemetry, o `traceparent` gravado no outbox segue como header comum (na posição ordenada) e o consumer processa as partições de um poll em sequência. `cd java && mvn -B install` precisa de Docker (Postgres e Redpanda).

## Testes

`make test` (unitários, `-race`) e `make test-integration` (Redpanda e Postgres via testcontainers).

## Build fora do workspace

O repositório compila e testa sozinho, sem o `go.work` e sem a raiz do workspace.

```bash
gh auth setup-git
```

```bash
export GOPRIVATE='github.com/kumi-blocks/*'
```

Os artefatos Java vêm do GitHub Packages. O `~/.m2/settings.xml` precisa de um `server` com id `github-kumi` e um token com `read:packages` (`write:packages` para publicar):

```xml
<settings>
  <servers>
    <server>
      <id>github-kumi</id>
      <username>SEU_USUARIO_GITHUB</username>
      <password>${env.GITHUB_TOKEN}</password>
    </server>
  </servers>
</settings>
```

```bash
make lint test
```

```bash
make java-test
```

O módulo é `github.com/kumi-blocks/libs/kumi-events/go`, versionado pelas tags `go/vX.Y.Z`.
