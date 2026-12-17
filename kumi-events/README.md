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

```bash
make lint test
```

O módulo é `github.com/kumi-blocks/libs/kumi-events/go`, versionado pelas tags `go/vX.Y.Z`.
