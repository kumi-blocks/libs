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

- `NewDB(pool, postgres.WithSchemaSuffixes("ledger", "catalog"))` faz o tenant ocupar `<schema>_ledger` e `<schema>_catalog`, nessa ordem no `search_path`. O primeiro é o `current_schema()`, onde o outbox precisa estar. Sem a opção, o `search_path` é só `<schema>`.
- `InTx` exige tenant no contexto (`KUMI-0013`) e um `Resources.Schema` aceito por `tenancy.ValidateSchema` (`public` não vale).
- O padrão é `READ COMMITTED` com até 3 tentativas em falha de serialização ou deadlock; esgotadas, o erro é `KUMI-0006`. A função roda de novo do começo, então não pode ter efeito fora da transação.
- Não chame `InTx` dentro de `InTx`: a chamada interna abre outra transação.
- O role da aplicação precisa ser `NOSUPERUSER` e sem `BYPASSRLS`. Com esses privilégios o Postgres ignora a RLS sem avisar.
- O DDL do outbox é `go/outbox/schema.sql`, aplicado em cada schema de tenant.

## Relay

`FetchPending`, `MarkPublished` e `MarkFailed` rodam dentro do mesmo `InTx`, um tenant por vez. A entrega é pelo menos uma vez. Relays concorrentes não recebem a mesma linha, mas podem publicar eventos do mesmo agregado fora de ordem.

## Java (`kumi-store-spring-boot-starter`)

Starter em `java/`, mesmo contrato da versão Go. Depende do `kumi-tenancy` e do `spring-boot-starter-jdbc`, e só liga quando existe um `DataSource`.

| Bean | O que faz |
|---|---|
| `TenantTransactionService` | `runInTransaction`/`callInTransaction`: lê o tenant do `TenantContext` (`KUMI-0013`), abre `READ COMMITTED`, aplica `set_config('kumi.tenant_id')` e `search_path` e repete até 3 vezes em `40001`/`40P01` (depois `KUMI-0006`). `TransactionOptions` muda isolamento, `readOnly` e tentativas. `callInSavepoint` abre um `SAVEPOINT` dentro da transação. |
| `OutboxRepository` | `writeMessages` grava `OutboxMessage` na transação corrente; `fetchPending` (`FOR UPDATE SKIP LOCKED`), `markPublished` e `markFailed` para o relay. |
| `IdempotencyService` | ADR-0007: `buildKey` (SHA-256 de prefixo versionado + JSON com chaves ordenadas, `KUMI-0007` sem chave) e `callIdempotent`, que abre a transação, pega o advisory lock (`KUMI-0009`), faz replay (`Idempotent-Replayed: true`) ou `KUMI-0008`, e guarda sucesso e erro 4xx de negócio. 5xx, `KUMI-0009` e `KUMI-0006` não são guardados. |

```java
IdempotencyKey key = idempotency.buildKey("POST /v1/ledgers", "kagi.create_ledger.v1\n", idempotencyKey, request);
IdempotentResult<Ledger> result = idempotency.callIdempotent(key, 201, Ledger.class, () -> {
    Ledger ledger = repository.insert(request);
    outbox.writeMessages(buildEvent(ledger));
    return ledger;
});
Ledger ledger = result.readValue();
```

`readValue()` lança o erro guardado (com `Idempotent-Replayed: true` no replay); o handler põe o mesmo header na resposta de sucesso quando `result.replayed()`. Códigos de erro do bloco entram no replay se forem beans `ErrorDefinition`.

| Propriedade | Padrão | Uso |
|---|---|---|
| `kumi.store.schema-suffixes` | vazio | o mesmo que `WithSchemaSuffixes` |
| `kumi.store.idempotency-retention` | `7d` | `expires_at` das chaves |

### JPA

Quando a aplicação tem um `EntityManagerFactory` (JPA no classpath), o `TenantTransactionService` abre a transação por um `JpaTransactionManager` sobre ele (ADR-0025). Assim o `set_config`, os repositórios JPA, a outbox e qualquer `JdbcTemplate` do mesmo `DataSource` usam a mesma conexão e a mesma transação, sob RLS. Sem JPA, a transação continua num `JdbcTransactionManager`, como antes.

- Trabalho de tenant passa sempre pelo `TenantTransactionService`, nunca por `@Transactional`: sem o `set_config`, o RLS esconde as linhas.
- `spring.jpa.open-in-view=false`: com o OSIV, o `EntityManager` do request atravessaria transações de tenant diferentes.
- Cada tentativa do retry abre um `EntityManager` novo.
- O rollback de `callInSavepoint` não limpa o contexto de persistência: dentro do savepoint use SQL, ou chame `clear()` depois do rollback.

O DDL está no classpath: `kumi/store/outbox/schema.sql` (igual ao `go/outbox/schema.sql`) e `kumi/store/idempotency/schema.sql`. `cd java && mvn -B install` roda os testes com Testcontainers (Docker).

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

O módulo é `github.com/kumi-blocks/libs/kumi-store/go`, versionado pelas tags `go/vX.Y.Z`.
