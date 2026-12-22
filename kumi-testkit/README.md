# kumi-testkit

Infra de testes de integração da Kumi: contêineres, tenants, token local e asserts de CloudEvents. Só entra aqui o que pelo menos duas suítes repetiam.

Serve os testes de integração de todos os serviços da Kumi.

## Objetivo

Cada suíte sobe Postgres, Redpanda e os emuladores de storage do mesmo jeito, com tenants e tokens locais, sem copiar código de teste entre repositórios.

## Exemplo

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
| `outagetest` | `StartForURL(t, url)` põe um proxy TCP na frente de um servidor (o Postgres) e devolve a URL que passa por ele; `Cut` derruba as conexões e recusa as novas até o `Restore`. Não serve para o Kafka: o broker anuncia o próprio endereço |
| `tenanttest` | `NewShared(schemas...)` e `NewSingle(schema)` com `tenancy.Config` e resolver prontos; `NewTenant` e `NewContext` para um tenant avulso; `NewFixture(produto, n)` é o registro de tenants, com `AddTenant` e `AddTenantWith(tenant, outros produtos...)` para um tenant que contratou mais de um produto; `NewExtensionFixture(extensão, n)` é o mesmo com a extensão ligada; `ChangeRecord(tid, mudança)` publica a versão seguinte do registro de um tenant (desligar uma extensão, suspender, trocar `kind`); `WriteFile` grava o `tenants.json` com o `registry.EncodeFile`, os bytes que a licença confere |
| `miniotest` | MinIO (`bitnamilegacy/minio`) com uma chave de cifra estática: `CreateBucket(ctx, nome, lock)` cria o bucket com SSE-S3 padrão e, com `lock`, object lock; `Configure(t)` preenche `STORAGE_*` da `kumi-storage` (provedor `s3`, path style, sem TLS, cifra exigida) |
| `authtest` | Access tokens ES256 (`typ: at+jwt`) assinados por um emissor de teste, com um `kid` opaco fixo por chave (`authtest-<hash da chave>`, o mesmo para todo tenant, como o emissor real): `SetToken(req, tenantID, escopos...)`, `BuildToken`, `NewVerifier(opts...)` (verificador `kumi-auth` com a chave de teste; `auth.WithRevocations(registry)` liga a revogação), `NewIssuer()` para forjar com outra chave, `Token{IssuedAt: ...}` para um `iat` no passado, `Token{AuthMethods: []string{"pwd", "mfa"}, AuthTime: time.Now()}` para uma pessoa com MFA recente, `Token{Caller: auth.CallerOperator}` para a claim `kumi_caller` (vazio: pessoa com `AuthMethods`, senão app; `NoCaller` a omite), `FindUnchallengedRoutes(router, contrato, esquema)` para o teste de conformidade das marcas, `FindUndeniedRoutes(router, política)` para toda recusa de um contrato com `callers`, `CheckMatrixFile(arquivo, política, update)` para a matriz de acesso versionada, `FindCallerChecks(raiz, exceções...)` para o código que decide quem chama fora do `kumi-auth`, `SetAuthEnv(t)` sobe um JWKS e preenche `AUTH_*` para `bootstrap.Run` |

## Regras

- Opções do testcontainers passam direto: `pgtest.Start(ctx, tcpostgres.WithDatabase("x"))`, `kafkatest.Start(ctx, redpanda.WithAutoCreateTopics())`.
- Os asserts de CloudEvents comparam com os nomes de header do protocolo, não com as constantes do kumi-events, para pegar uma mudança acidental no fio.
- O token não tem `scope`: o leitor local só lê `tid`. Escopos entram quando o kumi-auth (KUM-15) validar tokens.
- Todo produto com `step_up` ou `fresh_mfa` no `x-kumi-scopes` tem um teste que chama `authtest.FindUnchallengedRoutes` com o próprio router e o próprio contrato e espera uma lista vazia (ADR 40). O router precisa confiar no emissor `authtest.Default()`. Banco não é preciso: o pedido recusado não chega à operação.
- Todo produto com `callers` no `x-kumi-scopes` tem três testes (ADR 42), sem banco: `authtest.FindUndeniedRoutes` com o próprio router, uma vez por instalação em que roda, no lugar de `FindUnchallengedRoutes`; `authtest.CheckMatrixFile` com o arquivo versionado ao lado do contrato; e `authtest.FindCallerChecks` na raiz do código, com as exceções listadas e o motivo de cada uma. Os três esperam nenhum achado. O router do teste resolve qualquer tenant e não tem casos de uso por trás: um pedido que passa chega à operação, e o panic dela é o achado.
- Valkey não está aqui porque nenhuma suíte usa.
- Revogação no Go: `revocation.BuildRecord(...)` do `kumi-auth` monta o `kagi.access.revoked.v1` para publicar no Redpanda do `kafkatest`; para um teste sem Kafka, `revocation.NewRegistry(...)` com `Record(...)` direto e `authtest.NewVerifier(auth.WithRevocations(registry))`.

## Testar

Dentro desta pasta:

```bash
make test
make lint
```

O módulo é `github.com/kumi-blocks/libs/kumi-testkit/go`. Um serviço o usa por `replace` para um checkout do `libs` ao lado dele, e os módulos irmãos deste repositório se acham do mesmo jeito. O [README da raiz](../README.md) explica os módulos e as versões.

## ADRs

- [16: Rotação, audiência por recurso, DPoP e MFA nos escopos de dinheiro](https://github.com/kumi-blocks/architecture/blob/develop/adr/16-seguranca-do-token-rotacao-audiencia-dpop-mfa.md)
- [40: MFA recente em contrato, planos e licenças, imposta pela API](https://github.com/kumi-blocks/architecture/blob/develop/adr/40-mfa-recente-imposta-pela-api.md)
- [21: Fim do Hashira, tenants pelo Kanri e dados por RLS nos produtos](https://github.com/kumi-blocks/architecture/blob/develop/adr/21-fim-do-hashira-tenants-pelo-kanri-e-rls-nos-produtos.md)
- [33: `kumi-storage`, uma porta única de object storage](https://github.com/kumi-blocks/architecture/blob/develop/adr/33-kumi-storage-object-storage-unificado.md)
- [41: Nagare e Kiroku são extensões que o cliente liga e desliga](https://github.com/kumi-blocks/architecture/blob/develop/adr/41-nagare-e-kiroku-sao-extensoes.md)
