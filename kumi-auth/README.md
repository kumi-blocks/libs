# kumi-auth

Validação local do access token da Kumi e autorização por `resource:action`. O serviço não chama o emissor a cada requisição: busca o JWKS, guarda em cache e confere a assinatura em memória. A parte Java espera os starters (KUM-17).

Pacotes: `github.com/kumi-blocks/libs/kumi-auth/go/auth` (verificação, escopos, HTTP), `github.com/kumi-blocks/libs/kumi-auth/go/grpcauth` (interceptors gRPC), `github.com/kumi-blocks/libs/kumi-auth/go/rotation` (nova busca do JWKS por evento) e `github.com/kumi-blocks/libs/kumi-auth/go/revocation` (revogação imediata por evento). Usa `github.com/go-jose/go-jose/v4`.

## Token

Um formato de token só, o access token emitido pelo Casdoor com o Kagi (ADR-0031). Não há perfil para token de outro emissor: o IdP do cliente entra por federação no nosso IdP.

- Algoritmo aceito: só `ES256`. `EdDSA`, `none`, `HS*`, `RS*` e qualquer outro são recusados antes de olhar a chave, mesmo que a chave esteja no JWKS. O cabeçalho `typ` precisa ser `at+jwt` (RFC 9068; aceita também `application/at+jwt`), para que um id token ou outro JWT assinado pela mesma chave nunca passe como access token. `crit` é recusado, e `jku`, `x5u`, `jwk` e `x5c` são ignorados. O `kid` é obrigatório e opaco: precisa existir no JWKS, e a chave precisa ser do tipo do `alg` (e, se o JWK declarar, `use: sig` e o mesmo `alg`). O `kid` não carrega o tenant: uma chave só assina todos os tenants.
- Claims: `iss` igual a `AUTH_ISSUER`; `aud` contendo `AUTH_AUDIENCE`; `exp` e `iat` obrigatórios (a revogação depende do `iat`); `nbf` respeitado; folga de `AUTH_LEEWAY` (padrão `30s`, máximo `5m`).
- `Claims`: `TenantID` (claim `tid`, UUID, obrigatório), `Subject` (`sub`), `ClientID` (`client_id`), `Scopes` (`scope`, separado por espaço), `Issuer`, `IssuedAt` (`iat`), `ExpiresAt`.

## JWKS

`NewRemoteKeySet(url)` busca o JWKS na primeira requisição e de novo quando passa `AUTH_JWKS_REFRESH_EVERY` (padrão `10m`) ou quando chega um `kid` desconhecido, no máximo uma vez a cada `AUTH_JWKS_MIN_REFRESH_WAIT` (padrão `30s`; 1s enquanto nunca conseguiu buscar). Falha de busca mantém as chaves anteriores. Sem nenhuma chave obtida, a resposta é `503 KUMI-0015`. `NewStaticKeySet(keys...)` serve para testes. `RemoteKeySet.Invalidate()` descarta as chaves em cache: a próxima requisição busca o JWKS de novo, e uma chave que saiu do JWKS deixa de valer na hora (se o emissor estiver fora do ar nesse momento, a resposta é 503 até a busca voltar). `RemoteKeySet.Refresh(ctx)` busca o JWKS sem segurar o cache: as verificações seguem com as chaves atuais enquanto a busca roda, e uma falha mantém as chaves. Chame em segundo plano e a cada rotação, para a verificação nunca esperar o emissor.

## Rotação de chave (`kagi.key.rotated`)

O Kagi publica `kagi.key.rotated` (aceito também como `kagi.key.rotated.vN`) no tópico `kagi.key.v1`, em CloudEvents, quando gira a chave; na rotação de emergência, o `kid` comprometido já saiu do JWKS. Cada réplica chama `RemoteKeySet.Refresh`: o cache só é trocado quando a busca termina, para não responder 503 se o emissor estiver lento (ADR `03`, D7). O teste de integração usa um evento falso no Redpanda do `kumi-testkit`.

- `rotation.NewWatcher(rotation.WatcherConfig{Brokers: ...}, keys)` é um componente (`Name`/`Run`) para o `app.AddWorker`. Lê **sem consumer group**, a partir do fim do tópico: toda réplica recebe todo evento e busca o JWKS de novo. Um consumer group entregaria cada evento a uma réplica só. Eventos perdidos enquanto o processo estava fora não importam: ao subir, o cache começa vazio.
- `rotation.NewHandler(keys, logger)` devolve um `consumer.Handler` do `kumi-events`, para um serviço que já consome esse tópico (ignora outros tipos).
- `rotation.BuildRecord(...)` monta o registro que o Kagi deve publicar, para fakes e testes.

## Revogação imediata (`kagi.access.revoked`)

O access token dura 5 minutos. Para valer antes disso, o Kagi publica `kagi.access.revoked` (aceito também como `kagi.access.revoked.vN`) no tópico `kagi.access.v1`, em CloudEvents com a extensão `tenantid`, quando desativa um app ou usuário, reseta o MFA ou suspende o tenant (ADR-0031, item 6). O payload:

```json
{"tenant_id": "<uuid>", "subject": "<sub, opcional>", "client_id": "<opcional>", "not_before": "<RFC3339>"}
```

Sem `subject` e sem `client_id`, a revogação vale para o tenant inteiro. O `tenant_id` precisa ser o mesmo da extensão `tenantid`.

- `revocation.NewRegistry(lookback)` guarda as revogações em memória. Com `auth.WithRevocations(registry)` no `NewVerifier`, um token cujo `tid` bate e cujo `sub` bate, ou `client_id` bate, ou a revogação é do tenant, e cujo `iat` é anterior ao `not_before`, é recusado com `401 KUMI-0002` (`token revoked`). Cada entrada some depois do `lookback`, contado do `not_before`: a essa altura todo token emitido antes já expirou.
- `revocation.NewWatcher(revocation.WatcherConfig{Brokers: ..., Lookback: ...}, registry)` é um componente (`Name`/`Run`), como o da rotação. Lê **sem consumer group**, a partir do offset do timestamp `agora − lookback`, e depois segue o tópico: toda réplica recebe toda revogação, e um processo que sobe reconstrói o estado sozinho, sem chamada por requisição. `watcher.Ready` é um `app.ReadinessCheck`: falha (`ErrNotCaughtUp`) até o watcher ler o tópico até onde ele terminava quando `Run` começou, para a réplica nova não receber tráfego antes de conhecer as revogações. Registre com `a.AddReadinessCheck("access-revocations", watcher.Ready)`.
- `revocation.NewHandler(registry, logger)` devolve um `consumer.Handler` para um serviço que já consome o tópico; `revocation.BuildRecord(...)` monta o registro que o Kagi deve publicar, para fakes e testes.
- `revocation.Config` lê `AUTH_REVOCATION_BROKERS`, `AUTH_REVOCATION_TOPIC` (padrão `kagi.access.v1`) e `AUTH_REVOCATION_LOOKBACK` (padrão `20m`, o TTL do token mais a folga com margem).

```go
revocations := revocation.NewRegistry(cfg.Revocation.Lookback)
verifier, err := auth.NewVerifier(keys, cfg.Auth.Issuer, cfg.Auth.Audience, cfg.Auth.Leeway, auth.WithRevocations(revocations))
watcher, err := revocation.NewWatcher(revocation.WatcherConfig{Brokers: cfg.Revocation.Brokers, Topic: cfg.Revocation.Topic, Lookback: cfg.Revocation.Lookback, Logger: logger}, revocations)
app.AddAPI(watcher)
```

## gRPC

`grpcauth.UnaryServerInterceptor(verifier, policy, resolver, logger)` e `grpcauth.StreamServerInterceptor(...)` fazem a mesma checagem do HTTP: token do metadata `authorization` (`Bearer ...`), permissão da `RoutePolicy` chaveada pelo nome completo do método (`/pacote.Servico/Metodo`), tenant no contexto (no stream, `ServerStream.Context()` já traz claims e tenant). Erro: `google.rpc.Status` com o código gRPC do catálogo e `ErrorInfo{reason: "<KUMI-NNNN>", domain: "kumi.dev"}` (ADR-0003): `Unauthenticated` para `KUMI-0002`/`KUMI-0013`, `PermissionDenied` para `KUMI-0004`, `Unavailable` para `KUMI-0015`.

## Conformance

`conformance/tokens.yaml` traz os casos como dados, para o starter Java (KUM-17) rodar os mesmos: JWKS público, `issuer`, `audience`, `leeway` e o instante `now`; cada token com o resultado esperado (claims ou o código `KUMI-*`); casos de `scope` × permissão exigida; formatos de permissão válidos e inválidos; e, na seção `revocation`, revogações a registrar no instante `now` com o `lookback` e os tokens que elas recusam ou deixam passar (rodados em `go/revocation` e no Java). Os tokens são gerados com chaves derivadas de sementes fixas por `go test ./auth -run TestConformanceTokens -update` (em `go/`) e conferidos pelo mesmo teste sem `-update`.

## Autorização

`Permission` é `recurso:ação` em minúsculas, com o recurso podendo ter partes (`ledger:transactions:write`). Sem curinga: o token precisa trazer o escopo exato. `Require(ctx, p)` e `Claims.Allows(p)` negam por padrão. `RoutePolicy` mapeia o padrão do `http.ServeMux` (`r.Pattern`, ex. `POST /v1/transactions`) para a permissão; padrão sem entrada responde 403. Padrões passados como `authenticatedOnly` só exigem token válido (útil para o 404 genérico).

O mapa sai do contrato do produto, não de tabela escrita à mão: `auth.NewRoutePolicyFromOpenAPI(spec, "bearerAuth")` lê o OpenAPI (JSON ou YAML) e monta a `RoutePolicy` com o padrão `"<MÉTODO> <path>"` de cada operação. Toda operação precisa nomear exatamente um escopo do esquema, na própria `security` ou no `security` do documento; operação sem escopo, com mais de um ou com permissão malformada faz a partida falhar.

## HTTP

```go
cfg, err := config.Load[auth.Config]()
verifier, err := auth.NewVerifierFromConfig(cfg)
policy, err := auth.NewRoutePolicyFromOpenAPI(contract, "bearerAuth")
authenticate := auth.NewMiddleware(verifier, policy, tenantResolver, logger)
mux.Handle("POST /v1/transactions", authenticate(handler))
```

O middleware precisa rodar dentro do `ServeMux` (para ver `r.Pattern`). Ordem: token, escopo da rota, tenant (`kumi-tenancy`). Respostas `application/problem+json`:

| Caso | Resposta |
|---|---|
| sem `Authorization: Bearer`, token malformado, assinatura inválida, algoritmo não aceito, `kid` desconhecido, expirado, `iss`/`aud` errados, sem `tid`, token revogado | 401 `KUMI-0002`, `WWW-Authenticate: Bearer error="invalid_token"` |
| falta escopo ou rota sem política | 403 `KUMI-0004`, `WWW-Authenticate: Bearer error="insufficient_scope"` |
| tenant do `tid` não configurado | 401 `KUMI-0013` (do `kumi-tenancy`) |
| JWKS indisponível | 503 `KUMI-0015` |

## Configuração

| Variável | Padrão | Uso |
|---|---|---|
| `AUTH_JWKS_URL` | — | obrigatória |
| `AUTH_ISSUER` | — | obrigatória |
| `AUTH_AUDIENCE` | — | obrigatória |
| `AUTH_LEEWAY` | `30s` | folga de relógio |
| `AUTH_JWKS_REFRESH_EVERY` | `10m` | idade máxima do cache |
| `AUTH_JWKS_MIN_REFRESH_WAIT` | `30s` | intervalo mínimo entre buscas por `kid` desconhecido |
| `AUTH_REVOCATION_BROKERS` | — | liga o watcher de revogação (no Java, sem ela usa `KAFKA_BROKERS`) |
| `AUTH_REVOCATION_TOPIC` | `kagi.access.v1` | tópico das revogações |
| `AUTH_REVOCATION_LOOKBACK` | `20m` | quanto o watcher relê ao subir e quanto cada revogação fica guardada |

`make test-integration` sobe um Redpanda (testcontainers) para os testes da rotação e da revogação.

Testes de serviço: `github.com/kumi-blocks/libs/kumi-testkit/go/authtest` assina tokens reais e devolve um `Verifier` com a chave de teste.

## Java (`java/`)

`tech.kumi:kumi-auth-spring-boot-starter`, mesmo contrato do Go, sem biblioteca JOSE: a assinatura é verificada com a JDK (`Ed25519` e `SHA256withECDSAinP1363Format`).

| Classe | Papel |
|---|---|
| `TokenVerifier` | só EdDSA e ES256, `kid` opaco que precisa estar no JWKS, `crit` recusado, `exp` obrigatório, `iss` exato, `aud` contém, `nbf`/`iat` com leeway, `tid` UUID não nulo, token revogado recusado; falha é `KUMI-0002`, JWKS fora do ar é `KUMI-0015` |
| `JwksClientAdapter` (`IJwksClientPort`) | mesmo cache do Go: busca preguiçosa, refresh a cada `AUTH_JWKS_REFRESH_EVERY` ou em kid desconhecido limitado por `AUTH_JWKS_MIN_REFRESH_WAIT` (1s até a primeira busca dar certo), mantém as chaves antigas se o refresh falha, `invalidate()` |
| `RoutePolicy` | `"<MÉTODO> <padrão Spring>"` → `recurso:ação`, negação por padrão, rotas só autenticadas |
| `AuthInterceptor` | token → política → (o `TenantInterceptor` do `kumi-tenancy` roda depois); `WWW-Authenticate` igual ao Go |
| `AuthContext` | claims da requisição atual |
| `KeyRotationWatcher` | com `KAFKA_BROKERS` definido, lê `AUTH_ROTATION_TOPIC` (padrão `kagi.key.v1`) sem grupo, a partir do fim, e chama `invalidate()` em `kagi.key.rotated` (ou `.vN`), como o watcher Go |
| `RevocationRegistry` | revogações em memória por `AUTH_REVOCATION_LOOKBACK`, consultadas pelo `TokenVerifier`, com a mesma regra do Go |
| `AccessRevocationWatcher` | com `AUTH_REVOCATION_BROKERS` (ou `KAFKA_BROKERS`) definido, lê `AUTH_REVOCATION_TOPIC` (padrão `kagi.access.v1`) sem grupo, a partir do offset de `agora − AUTH_REVOCATION_LOOKBACK`, e registra cada `kagi.access.revoked` (ou `.vN`) |

O serviço declara um bean `RoutePolicy`; sem ele, toda rota é negada. Os testes rodam todos os casos de `conformance/tokens.yaml`. Ainda não existem no Java os interceptors gRPC: nenhum serviço Java expõe gRPC por enquanto.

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

O módulo é `github.com/kumi-blocks/libs/kumi-auth/go`, versionado pelas tags `go/vX.Y.Z`.
