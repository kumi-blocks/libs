# kumi-store

Postgres para os serviços Go da Kumi: pool com tracing, unidade de trabalho por tenant e outbox.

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

## Testes

`make test` roda os unitários. `make test-integration` precisa de Docker (testcontainers).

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

O módulo é `github.com/kumi-blocks/libs/kumi-store/go`, versionado pelas tags `go/vX.Y.Z`.
