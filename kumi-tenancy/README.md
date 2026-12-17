# kumi-tenancy

Contexto de tenant da Kumi: resolve o tenant a partir do claim `tid` de um JWT já verificado e coloca no `context.Context` o `Tenant` com seus recursos (hoje, o schema do Postgres). Os casos em `conformance/` são dados, independentes da linguagem.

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

## Registro de tenants (`github.com/kumi-blocks/libs/kumi-tenancy/go/registry`, ADR 09 e 13)

O estado de cada tenant em memória, alimentado pelo Kanri (`kanri.tenant.v1`) no SaaS ou por um arquivo no BYOC. O produto decide por requisição sem chamar o Kanri.

```go
reg := registry.New()
feed, err := registry.NewFeed(cfg.Registry, reg, cfg.KafkaBrokers, logger) // TENANCY_FEED=kafka|file
gate, err := registry.NewGate(reg, "kura", resolver)                       // resolver: o de hoje, que dá o schema
authenticate := auth.NewMiddleware(verifier, policy, gate, logger)
app.AddAPI(feed)
app.AddReadinessCheck("tenant-registry", feed.Ready)
```

| Variável | Padrão | Uso |
|---|---|---|
| `TENANCY_FEED` | vazio | `kafka` ou `file`; vazio = sem registro (transição, ADR 13 seção 8) |
| `TENANCY_PRODUCT` | — | produto do serviço; o Kura e o Nagare fixam no código |
| `TENANCY_FEED_TOPIC` | `kanri.tenant.v1` | tópico compactado, 1 partição |
| `TENANCY_FEED_BROKERS` | `KAFKA_BROKERS` | brokers do tópico |
| `TENANCY_FEED_FILE` | `/etc/kumi/tenancy/tenants.json` | arquivo do BYOC |
| `TENANCY_FEED_RELOAD_EVERY` | `60s` | releitura do arquivo |
| `TENANCY_FEED_STALE_AFTER` | `90s` | idade do último batimento (ou leitura boa) a partir da qual o feed avisa |

- **Registro (`Record`):** o corpo do evento do `09` seção 4.2. Versão menor ou igual à que o registro tem é ignorada; valor nulo (tombstone) tira o tenant.
- **Admissão (`Gate`):** tenant desconhecido, `provisioning`, `suspended` ou `closed` → 401 `KUMI-0013`; produto fora do mapa → 403 `KUMI-0003`; `usage_blocked` → 403 `KUMI-0016`. Depois chama o resolver de dentro e devolve o `Tenant` com `Status` e `Entitlement` (`rate`, `resource_limits`, `usage_blocked`). Use só na requisição HTTP: os consumidores de eventos seguem com o resolver de dentro.
- **Kafka (`KafkaFeed`):** lê do offset 0 sem grupo; fica pronto ao chegar no fim que o tópico tinha na partida (tópico vazio: pronto na hora; tópico ausente ou broker fora: não pronto). Confere na partida que o tópico é `cleanup.policy=compact` com 1 partição e, se não for, para o produto. A cada batimento (`_checkpoint`) compara `tenants` e `digest`; se não bater, relê o tópico até o batimento num registro novo e troca de uma vez; se ainda não bater, segue com o que leu e conta em `kumi.tenancy.digest_mismatch`.
- **Arquivo (`FileFeed`):** lista JSON de `Record`. Sem arquivo bom na partida, o produto não sobe; arquivo ruim depois mantém o último bom.
- **Frescor:** sem batimento que bate (ou leitura boa) por `TENANCY_FEED_STALE_AFTER`, um `WARN`. A prontidão não cai: o produto segue com o último estado (`09` seção 4.5).
- **Métricas:** `kumi.tenancy.feed_age_seconds`, `kumi.tenancy.tenants`, `kumi.tenancy.digest_mismatch`.
- **Digest:** XOR dos 8 primeiros bytes de `sha256(tid ‖ version)` (16 bytes do UUID, versão em 8 bytes big-endian), em hex. `registry.HashVersion` e `FormatDigest` são o que o Kanri usa para publicar. Casos em `conformance/registry.yaml`.

Integração: `make test-integration` sobe um Redpanda e cobre carga e prontidão, suspensão, reativação, encerramento, tombstone, perda do tópico, digest que não bate e tópico mal configurado.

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

## Provisionamento (`github.com/kumi-blocks/libs/kumi-tenancy/go/provisioning`, ADR-0012)

O lado do bloco do protocolo de provisionamento do Hashira. O bloco implementa `Provisioner` (`Provision(ctx, tenant, placement) ([]Step, error)`, idempotente) e roda o `Worker`:

```go
worker, err := provisioning.NewWorker(provisioning.Config{Block: "kura", Brokers: brokers, Source: "/kura", Logger: logger}, provisioner)
app.AddWorker(worker)
```

- Consome `hashira.provisioning.requested.v1` em `hashira.provisioning.v1` no grupo `<block>-provisioner`; ignora pedido de outro bloco.
- Ação diferente de `provision` ou schema inválido responde `failed` no passo `schema`, para a saga não esperar o timeout.
- Responde `hashira.provisioning.completed.v1` ou `.failed.v1` direto em `hashira.provisioning.replies.v1` (sem outbox, o schema pode nem existir): chave, `tenantid` e `subject` = tenant gerenciado, `run_id` e `attempt` ecoados, `steps` feitos, `failed_step` (de um `*StepError`, ou o próximo passo não feito) e `error` cortado em 1000 caracteres.
- Commit do offset depois de responder; o Hashira reenvia sem resposta em 60 s, então repetição é normal.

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

O módulo é `github.com/kumi-blocks/libs/kumi-tenancy/go`, versionado pelas tags `go/vX.Y.Z`.
