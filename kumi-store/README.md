# kumi-store

Postgres para os serviços Go da Kumi: pool com tracing, unidade de trabalho por tenant e outbox.

Serve todos os serviços da Kumi que usam Postgres.

## Objetivo

Cada transação roda no tenant do contexto, com RLS, e grava o outbox na mesma transação do efeito.

## Uso

```go
pool, err := postgres.NewPool(ctx, cfg.Database)
application.AddReadinessCheck("postgres", postgres.NewReadinessCheck(pool))
db := postgres.NewDB(pool)

err = db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
	if err := repository.Insert(ctx, tx, account); err != nil {
		return err
	}
	return outbox.Write(ctx, tx, event)
})
```

## Regras

- O schema é do produto, não do tenant (ADR 21): `NewDB(pool, postgres.WithSchema("kura", "ledger", "catalog"))` põe `kura_ledger` e `kura_catalog`, nessa ordem, no `search_path`; `WithSchema("nagare")` põe só `nagare`. O primeiro é o `current_schema()`, onde o outbox precisa estar. Todos os tenants dividem esses schemas, e o RLS os separa.
- `InTx` exige tenant no contexto (`KUMI-0013`) e um `WithSchema` com nomes aceitos por `postgres.ValidateSchema` (`^[a-z][a-z0-9_]{0,62}$`, sem `public`, `information_schema` e `pg_*`); sem isso, `KUMI-0014` antes de tocar o pool.
- O padrão é `READ COMMITTED` com até 3 tentativas em falha de serialização ou deadlock; esgotadas, o erro é `KUMI-0006`. A função roda de novo do começo, então não pode ter efeito fora da transação.
- Não chame `InTx` dentro de `InTx`: a chamada interna abre outra transação.
- O role da aplicação precisa ser `NOSUPERUSER` e sem `BYPASSRLS`. Com esses privilégios o Postgres ignora a RLS sem avisar.
- O DDL do outbox é `go/outbox/schema.sql`, aplicado uma vez no schema do produto. A política usa `NULLIF(current_setting('kumi.tenant_id', true), '')`: uma transação sem tenant não vê nem grava nada, mesmo numa conexão do pool que já teve tenant.

## Relay

`FetchPending`, `MarkPublished` e `MarkFailed` rodam dentro do mesmo `InTx`, um tenant por vez. A entrega é pelo menos uma vez. Relays concorrentes não recebem a mesma linha, mas podem publicar eventos do mesmo agregado fora de ordem.

`FetchRetryable` é o `FetchPending` sem as linhas em quarentena (`attempts >= maxAttempts`). `Requeue` e `RequeueQuarantined` zeram `attempts`, `DeletePublishedBefore` apaga em lotes as publicadas e `CountBacklog` conta pendentes, em quarentena e a idade da mais velha. O relay da `kumi-events` usa as quatro.

## Configuração

`postgres.Config`, lida do ambiente:

| Variável | Padrão |
|---|---|
| `DATABASE_URL` | obrigatória |
| `DATABASE_MAX_CONNS` | `10` |
| `DATABASE_MIN_CONNS` | `0` |
| `DATABASE_MAX_CONN_LIFETIME` | `1h` |

## Testes

`make test` roda os unitários. `make test-integration` precisa de Docker (testcontainers).

O módulo é `github.com/kumi-blocks/libs/kumi-store/go`. Um serviço o usa por `replace` para um checkout do `libs` ao lado dele, e os módulos irmãos deste repositório se acham do mesmo jeito. O [README da raiz](../README.md) explica os módulos e as versões.

## ADRs

- [07: Isolamento dos dados por tenant](https://github.com/kumi-blocks/architecture/blob/develop/adr/07-dados-isolamento-por-tenant.md)
- [15: Como a `kumi-events` implementa o ADR 08](https://github.com/kumi-blocks/architecture/blob/develop/adr/15-kumi-events-implementacao-do-08.md)
- [21: Fim do Hashira, tenants pelo Kanri e dados por RLS nos produtos](https://github.com/kumi-blocks/architecture/blob/develop/adr/21-fim-do-hashira-tenants-pelo-kanri-e-rls-nos-produtos.md)
