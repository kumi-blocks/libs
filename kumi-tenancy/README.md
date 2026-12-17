# kumi-tenancy

Contexto de tenant da Kumi: resolve o tenant a partir do claim `tid` de um JWT já verificado e coloca no `context.Context` o `Tenant` com seus recursos (hoje, o schema do Postgres). Os casos em `conformance/` valem para Go e, futuramente, Java.

## Configuração

| Variável | Modo | Descrição |
|---|---|---|
| `TENANCY_SOURCE` | ambos | `static` (padrão) ou `hashira`; `single` só aceita `static` |
| `TENANCY_MODE` | ambos | `shared` (padrão) ou `single` (BYOC) |
| `TENANCY_TENANTS` | shared | `<tenant_id>=<schema>` separados por vírgula |
| `TENANCY_TENANTS_FILE` | shared | caminho de um YAML; alternativa a `TENANCY_TENANTS` |
| `TENANCY_TENANT_ID` | single | id do único tenant |
| `TENANCY_SCHEMA` | single | schema do único tenant |

```yaml
tenants:
  - id: 01900000-0000-7000-8000-000000000001
    schema: acme
```

A inicialização falha com configuração incompleta, variável do outro modo, campo desconhecido no arquivo, tenant repetido ou schema usado por dois tenants.

Nome de schema: `^[a-z][a-z0-9_]{0,62}$`, exceto `public`, `information_schema` e o prefixo `pg_`.

## Uso

```go
cfg, err := config.Load[tenancy.Config]()
resolver, err := tenancy.NewStaticResolver(cfg)
handler := tenancy.NewMiddleware(resolver, readVerifiedTID, logger)(router)
```

- `readVerifiedTID` é um `tenancy.TIDFunc`: recebe só o contexto e devolve o `tid` que a autenticação verificou. O tenant nunca vem de header, path ou body. Sem `tid` ou com tenant desconhecido, a resposta é `401 KUMI-0013`.
- Dentro do serviço, `tenancy.Require(ctx)` devolve o tenant ou `KUMI-0013`.
- Workers percorrem `resolver.ListTenants()` e montam o contexto com `tenancy.WithTenant`.
- Eventos: `InjectEventTenant` grava a extensão CloudEvents `tenantid`; no consumidor, `RestoreEventContext` devolve o contexto com o tenant resolvido. Só use com eventos de produtores internos e confiáveis.

## Resolver via Hashira (`github.com/kumi-blocks/libs/kumi-tenancy/go/hashira`)

Com `TENANCY_SOURCE=hashira`, o tenant de cada requisição vem de `GET /v1/tenants/{id}/placements/{block}` do Hashira (ADR-0010), pelo cliente gerado `github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest`. `Tenant.Resources` traz `Schema`, `Database`, `TopicPrefix` e `Bucket` do placement do bloco.

| Variável | Padrão | Descrição |
|---|---|---|
| `TENANCY_HASHIRA_URL` | | URL da API do Hashira |
| `TENANCY_HASHIRA_BLOCK` | | bloco cujo placement é lido (o serviço pode fixar, o Kura usa `kura`) |
| `TENANCY_HASHIRA_TOKEN_URL` | | token endpoint client credentials (dev: `http://dev-issuer:8085/oauth2/token`; depois, o Kagi) |
| `TENANCY_HASHIRA_CLIENT_ID` / `_CLIENT_SECRET` | | credenciais do serviço, enviadas em Basic |
| `TENANCY_HASHIRA_AUDIENCE` / `_SCOPE` | `hashira` / `hashira:placement:read` | pedidos no token |
| `TENANCY_HASHIRA_TIMEOUT` | `2s` | timeout de cada consulta |
| `TENANCY_HASHIRA_DEFAULT_TTL` | `60s` | validade quando a resposta não traz `Cache-Control` |
| `TENANCY_HASHIRA_NEGATIVE_TTL` | `5s` | quanto tempo um tenant desconhecido (404) fica lembrado |
| `TENANCY_HASHIRA_FAILURE_THRESHOLD` | `5` | falhas seguidas que abrem o breaker |
| `TENANCY_HASHIRA_OPEN_FOR` | `10s` | tempo aberto antes de deixar passar uma sonda |
| `TENANCY_HASHIRA_TOPIC` | `hashira.tenant.v1` | tópico dos eventos de tenant |

```go
tokens, err := hashira.NewClientCredentials(cfg.Hashira.Token)
resolver, err := hashira.NewResolver(cfg.Hashira, tokens, hashira.WithLogger(logger))
watcher, err := hashira.NewWatcher(hashira.WatcherConfig{Brokers: brokers, Logger: logger}, resolver)
app.AddAPI(watcher) // ou AddWorker: roda em todo processo que resolve tenants
```

- **Cache:** a resposta vale pelo `max-age` do `Cache-Control` (`no-store`/`no-cache` = 0). Vencida, é revalidada com `If-None-Match`; `304` renova a validade sem corpo. Consultas simultâneas do mesmo tenant viram uma só.
- **Eventos:** o `Watcher` lê `hashira.tenant.v1` **sem consumer group**, do fim do tópico, como o `rotation` da `kumi-auth`: cada réplica atualiza o próprio cache. Um `hashira.tenant.*` com payload `Tenant` grava o novo estado (status e placement) como vencido, que é revalidado na próxima requisição e é o que se serve se o Hashira cair. Sem payload legível, a entrada só vence; sem `subject`, o cache inteiro vence. Versão mais antiga não sobrescreve mais nova.
- **Breaker:** depois de `FAILURE_THRESHOLD` falhas seguidas (rede, timeout, `5xx`, `429`, `401` mesmo depois de trocar o token), o resolver para de chamar o Hashira por `OPEN_FOR`. Aberto, ou numa falha, quem está em cache continua atendido; tenant fora do cache recebe `503 KUMI-0015`. Depois, uma sonda por vez fecha ou reabre.
- **Recusas:** tenant desconhecido ou sem placement do bloco e tenant `suspended` recebem `401 KUMI-0013` (`unknown tenant` / `tenant is suspended`). Placement com schema inválido ou resposta de outro tenant é `500 KUMI-0014`.
- **Token:** `TokenSource` (`Token`, `Invalidate`). `ClientCredentials` é o client credentials do RFC 6749 com cache até 30 s antes de expirar; um `401` do Hashira descarta o token e tenta uma vez de novo. `StaticToken` serve para testes. O Kagi troca só a URL e as credenciais.
- **Enumeração:** o resolver não lista tenants (o escopo `hashira:placement:read` não permite). Quem percorre tenants (relay da outbox, partições, migrations) segue usando `TENANCY_TENANTS`.

- **Módulo:** `contracted=false` no placement, ou o bloco fora de `entitlements.modules` no evento, dá `403 KUMI-0003`.

Integração: `make test-integration` sobe um Redpanda e prova que duas réplicas aplicam o mesmo evento.

### Entitlements para a borda (`hashira.EntitlementsResolver`, ADR-0014)

`NewEntitlementsResolver(cfg, tokens, opts...)` lê `GET /v1/tenants/{id}/entitlements` (escopo `hashira:entitlements:read`) e devolve `Entitlements{TenantID, Modules, RateLimit{Name, RequestsPerSecond, Burst}, Version}`, com `Contracts(module)`. Usa as mesmas variáveis `TENANCY_HASHIRA_*` (sem `TENANCY_HASHIRA_BLOCK`), o mesmo breaker, `ETag` e `Cache-Control`, e implementa `Cache`, então o `Watcher` o atualiza com `hashira.tenant.v1`.

Diferença para o `Resolver`: resposta vencida é servida na hora e revalidada em segundo plano. Só a primeira consulta de um tenant espera o Hashira; um evento (suspensão, módulo removido, plano novo) vale assim que é lido. Tenant desconhecido ou suspenso é `401 KUMI-0013`; sem cache e com o Hashira fora, `503 KUMI-0015`. Quem usa é o `edge-torii`.

## Provisionamento (`github.com/kumi-blocks/libs/kumi-tenancy/go/provisioning`, ADR-0012)

O lado do bloco do protocolo de provisionamento do Hashira. O bloco implementa `Provisioner` (`Provision(ctx, tenant, placement) ([]Step, error)`, idempotente) e roda o `Worker`:

```go
worker, err := provisioning.NewWorker(provisioning.Config{Block: "kura", Brokers: brokers, Source: "kumi/core-kura", Logger: logger}, provisioner)
app.AddWorker(worker)
```

- Consome `hashira.provisioning.requested.v1` em `hashira.provisioning.v1` no grupo `<block>-provisioner`; ignora pedido de outro bloco.
- Ação diferente de `provision` ou schema inválido responde `failed` no passo `schema`, para a saga não esperar o timeout.
- Responde `hashira.provisioning.completed.v1` ou `.failed.v1` direto em `hashira.provisioning.replies.v1` (sem outbox, o schema pode nem existir): chave, `tenantid` e `subject` = tenant gerenciado, `run_id` e `attempt` ecoados, `steps` feitos, `failed_step` (de um `*StepError`, ou o próximo passo não feito) e `error` cortado em 1000 caracteres.
- Commit do offset depois de responder; o Hashira reenvia sem resposta em 60 s, então repetição é normal.

## Java (`java/`)

`tech.kumi:kumi-tenancy-spring-boot-starter`. Lê as mesmas variáveis (`TENANCY_MODE`, `TENANCY_TENANTS`, `TENANCY_TENANTS_FILE`, `TENANCY_TENANT_ID`, `TENANCY_SCHEMA`) com as mesmas regras e recusa subir com config inválida. O resolver via Hashira (`TENANCY_SOURCE=hashira`) ainda não existe no starter Java: fica para o KUM-66.

| Classe | Papel |
|---|---|
| `StaticTenantResolver` (`ITenantResolver`) | tenants da config; tenant desconhecido é `KUMI-0013` |
| `TenantContext` | tenant da thread atual (`requireTenant`, `runWithTenant`, `callWithTenant`) e `tenant_id` no MDC |
| `TenantInterceptor` | resolve o tenant só pelo claim `tid`, lido de um `ITenantClaimSource` (o `kumi-auth` fornece); header, path e body são ignorados |
| `EventTenantService` | extensão `tenantid` do CloudEvent: `injectTenant`, `extractTenantId`, `restoreTenant` |

Os testes rodam `conformance/config.yaml`, `schema.yaml`, `events.yaml` e `http.yaml`.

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

O módulo é `github.com/kumi-blocks/libs/kumi-tenancy/go`, versionado pelas tags `go/vX.Y.Z`.
