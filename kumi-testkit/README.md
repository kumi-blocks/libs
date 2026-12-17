# kumi-testkit

Infra de testes de integração da Kumi: contêineres, tenants, token local e asserts de CloudEvents. Só entra aqui o que pelo menos duas suítes repetiam.

```go
var server *pgtest.Server

func TestMain(m *testing.M) {
	os.Exit(testkit.Run(m, setUp))
}

func setUp(ctx context.Context, teardown *testkit.Teardown) error {
	var err error
	if server, err = pgtest.Start(ctx); err != nil {
		return err
	}
	teardown.Add(server.Terminate)
	return server.CreateTenantSchemas(ctx, []string{"t_one", "t_two"}, outboxDDL)
}
```

## Pacotes

| Pacote | O que dá |
|---|---|
| `testkit` | `Run` sobe a infra uma vez por pacote no `TestMain` e desmonta na ordem inversa; `WaitFor` espera uma condição por até 60s |
| `pgtest` | Postgres 18 com o role `kumi_app` (`NOSUPERUSER NOBYPASSRLS`), `AdminURL`/`AppURL`, `CreateDatabase`, `Exec` e `CreateTenantSchemas` (schema por tenant com grants de DML) |
| `kafkatest` | Redpanda, `CreateTopics`, `ReadRecords` do começo do tópico, `ReadHeader(s)` e `AssertCloudEvent` (`ce_type`, `ce_tenantid`, `ce_subject` e chave `<tenant>:<agregado>`) |
| `tenanttest` | `NewShared(schemas...)` e `NewSingle(schema)` com `tenancy.Config` e resolver prontos; `NewTenant` e `NewContext` para um tenant avulso |
| `authtest` | Access tokens ES256 (`typ: at+jwt`) assinados por um emissor de teste, com um `kid` opaco fixo por chave (`authtest-<hash da chave>`, o mesmo para todo tenant, como o emissor real): `SetToken(req, tenantID, escopos...)`, `BuildToken`, `NewVerifier(opts...)` (verificador `kumi-auth` com a chave de teste; `auth.WithRevocations(registry)` liga a revogação), `NewIssuer()` para forjar com outra chave, `Token{IssuedAt: ...}` para um `iat` no passado, `SetAuthEnv(t)` sobe um JWKS e preenche `AUTH_*` para `bootstrap.Run` |

## Regras

- Opções do testcontainers passam direto: `pgtest.Start(ctx, tcpostgres.WithDatabase("x"))`, `kafkatest.Start(ctx, redpanda.WithAutoCreateTopics())`.
- Os asserts de CloudEvents comparam com os nomes de header do protocolo, não com as constantes do kumi-events, para pegar uma mudança acidental no fio.
- O token não tem `scope`: o leitor local só lê `tid`. Escopos entram quando o kumi-auth (KUM-15) validar tokens.
- Valkey não está aqui porque nenhuma suíte usa.
- Revogação no Go: `revocation.BuildRecord(...)` do `kumi-auth` monta o `kagi.access.revoked` para publicar no Redpanda do `kafkatest`; para um teste sem Kafka, `revocation.NewRegistry(...)` com `Record(...)` direto e `authtest.NewVerifier(auth.WithRevocations(registry))`.

## Java (`java/`)

`tech.kumi:kumi-testkit-spring-boot-starter`, para os testes dos serviços Java.

| Classe | Papel |
|---|---|
| `TestTokenIssuer` | chave Ed25519 por instância, JWKS servido em `127.0.0.1` com uma chave só, `signToken(tid, escopos...)` com um `kid` opaco fixo por chave (`authtest-<hash da chave>`, ou o passado no construtor), `TestToken` para quebrar regras (inclusive `issuedAt`); `registerAuthProperties(registry)` aponta o `kumi-auth` para ele (`iss` `https://issuer.kumi.test`, `aud` `kumi-test`, como o `authtest` do Go) |
| `TestAccessRevocation` | `publishRevocation(brokers, tid, sub, clientId, notBefore)` publica um `kagi.access.revoked.v1` no tópico `kagi.access.v1`, no formato do Kagi, para o `AccessRevocationWatcher` do `kumi-auth`; `buildRecord(...)` só monta o registro |
| `PostgresTestContainer` | Postgres 18.7 compartilhado; `registerDataSource(registry)` |
| `RedpandaTestContainer` | Redpanda v26.3.2 compartilhado; `registerKafka(registry)` |
| `JsonSnapshot` | snapshot do JSON de um DTO: `assertSerialized(nome, dto)` compara byte a byte com `src/test/resources/snapshots/<nome>.json`, serializado pelo `JsonMapper` do Spring Boot; `assertRoundTrip` também lê de volta. `-Dkumi.snapshots.update=true` regrava |

`make java-test` exporta `DOCKER_HOST` como o `test-integration` do Go.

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

O módulo é `github.com/kumi-blocks/libs/kumi-testkit/go`, versionado pelas tags `go/vX.Y.Z`.
