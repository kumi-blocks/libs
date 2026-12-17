# kumi-auth

Validação local do access token da Kumi e autorização por `resource:action`. O serviço não chama o emissor a cada requisição: busca o JWKS, guarda em cache e confere a assinatura em memória. A parte Java espera os starters (KUM-17).

Pacotes: `github.com/kumi-blocks/libs/kumi-auth/go/auth` (verificação, escopos, HTTP), `github.com/kumi-blocks/libs/kumi-auth/go/grpcauth` (interceptors gRPC) e `github.com/kumi-blocks/libs/kumi-auth/go/rotation` (invalidação do JWKS por evento). Usa `github.com/go-jose/go-jose/v4`.

## Token

Regras do perfil `kumi` (padrão, `AUTH_PROFILE=kumi`). O perfil `external` está em [Emissor externo (BYOC)](#emissor-externo-byoc).

- Algoritmos aceitos: `EdDSA` e `ES256`. `none`, `HS*`, `RS*` e qualquer outro são recusados antes de olhar a chave. O `kid` é obrigatório, e a chave precisa ser do tipo do `alg` (e, se o JWK declarar, `use: sig` e o mesmo `alg`).
- Claims: `iss` igual a `AUTH_ISSUER`; `aud` contendo `AUTH_AUDIENCE`; `exp` obrigatório; `nbf` e `iat` respeitados; folga de `AUTH_LEEWAY` (padrão `30s`, máximo `5m`).
- `Claims`: `TenantID` (claim `tid`, UUID, obrigatório), `Subject` (`sub`), `ClientID` (`client_id`), `Scopes` (`scope`, separado por espaço), `Issuer`, `ExpiresAt`.

## JWKS

`NewRemoteKeySet(url)` busca o JWKS na primeira requisição e de novo quando passa `AUTH_JWKS_REFRESH_EVERY` (padrão `10m`) ou quando chega um `kid` desconhecido, no máximo uma vez a cada `AUTH_JWKS_MIN_REFRESH_WAIT` (padrão `30s`; 1s enquanto nunca conseguiu buscar). Falha de busca mantém as chaves anteriores. Sem nenhuma chave obtida, a resposta é `503 KUMI-0015`. `NewStaticKeySet(keys...)` serve para testes. `RemoteKeySet.Invalidate()` descarta as chaves em cache: a próxima requisição busca o JWKS de novo, e uma chave que saiu do JWKS deixa de valer na hora (se o emissor estiver fora do ar nesse momento, a resposta é 503 até a busca voltar). `RemoteKeySet.Refresh(ctx)` busca o JWKS sem segurar o cache: as verificações seguem com as chaves atuais enquanto a busca roda, e uma falha mantém as chaves. A borda (`edge-torii`) chama em segundo plano e a cada rotação, para a verificação nunca esperar o emissor.

## Rotação de chave (`kagi.key.rotated`)

O Kagi publica `kagi.key.rotated` (aceito também como `kagi.key.rotated.vN`) no tópico `kagi.key.v1`, em CloudEvents com a extensão `tenantid`. O teste de integração usa um evento falso no Redpanda do `kumi-testkit`. Só vale para o perfil `kumi`: um emissor externo não publica esse evento, e a troca de chave dele é coberta pelo refresh por `kid` desconhecido.

- `rotation.NewWatcher(rotation.WatcherConfig{Brokers: ...}, keys)` é um componente (`Name`/`Run`) para o `app.AddWorker`. Lê **sem consumer group**, a partir do fim do tópico: toda réplica recebe todo evento e derruba o próprio cache. Um consumer group entregaria cada evento a uma réplica só. Eventos perdidos enquanto o processo estava fora não importam: ao subir, o cache começa vazio.
- `rotation.NewHandler(keys, logger)` devolve um `consumer.Handler` do `kumi-events`, para um serviço que já consome esse tópico (ignora outros tipos).
- `rotation.BuildRecord(...)` monta o registro que o Kagi deve publicar, para fakes e testes.

## gRPC

`grpcauth.UnaryServerInterceptor(verifier, policy, resolver, logger)` e `grpcauth.StreamServerInterceptor(...)` fazem a mesma checagem do HTTP: token do metadata `authorization` (`Bearer ...`), permissão da `RoutePolicy` chaveada pelo nome completo do método (`/pacote.Servico/Metodo`), tenant no contexto (no stream, `ServerStream.Context()` já traz claims e tenant). Erro: `google.rpc.Status` com o código gRPC do catálogo e `ErrorInfo{reason: "<KUMI-NNNN>", domain: "kumi.dev"}` (ADR-0003): `Unauthenticated` para `KUMI-0002`/`KUMI-0013`, `PermissionDenied` para `KUMI-0004`, `Unavailable` para `KUMI-0015`.

## `kid` amarrado ao tenant

O `kid` de todo token tem de ser `<tid>-v<versão>` (ADR-0013): o verificador recusa com `KUMI-0002` um `kid` fora desse formato ou de outro tenant, mesmo com a assinatura válida. Com um issuer só e um JWKS com as chaves de todos os tenants, é isso que impede a chave de um tenant de assinar pelo outro. `auth.BuildKeyID`/`auth.ParseKeyIDTenant` (Go) e `KeyIdParser` (Java) montam e leem o formato.

## Conformance

`conformance/external-tokens.yaml` faz o mesmo para o perfil `external` (RS256, PS256, ES384, `kid` opaco, claim de tenant configurável, `scp`/`roles`, prefixo de escopo, tenancy compartilhada), gerado por `go test ./auth -run TestConformanceExternalTokens -update`.

`conformance/tokens.yaml` traz os casos como dados, para o starter Java (KUM-17) rodar os mesmos: JWKS público, `issuer`, `audience`, `leeway` e o instante `now`; cada token com o resultado esperado (claims ou o código `KUMI-*`); casos de `scope` × permissão exigida; e formatos de permissão válidos e inválidos. Os tokens são gerados com chaves derivadas de sementes fixas por `go test ./auth -run TestConformanceTokens -update` (em `go/`) e conferidos pelo mesmo teste sem `-update`.

## Autorização

`Permission` é `recurso:ação` em minúsculas, com o recurso podendo ter partes (`ledger:transactions:write`). Sem curinga: o token precisa trazer o escopo exato. `Require(ctx, p)` e `Claims.Allows(p)` negam por padrão. `RoutePolicy` mapeia o padrão do `http.ServeMux` (`r.Pattern`, ex. `POST /v1/transactions`) para a permissão; padrão sem entrada responde 403. Padrões passados como `authenticatedOnly` só exigem token válido (útil para o 404 genérico).

## HTTP

```go
cfg, err := config.Load[auth.Config]()
verifier, err := auth.NewVerifierFromConfig(cfg)
policy, err := auth.NewRoutePolicy(map[string]auth.Permission{"POST /v1/transactions": "ledger:transactions:write"}, "/v1/")
authenticate := auth.NewMiddleware(verifier, policy, tenantResolver, logger)
mux.Handle("POST /v1/transactions", authenticate(handler))
```

O middleware precisa rodar dentro do `ServeMux` (para ver `r.Pattern`). Ordem: token, escopo da rota, tenant (`kumi-tenancy`). Respostas `application/problem+json`:

| Caso | Resposta |
|---|---|
| sem `Authorization: Bearer`, token malformado, assinatura inválida, algoritmo não aceito, `kid` desconhecido, expirado, `iss`/`aud` errados, sem `tid` | 401 `KUMI-0002`, `WWW-Authenticate: Bearer error="invalid_token"` |
| falta escopo ou rota sem política | 403 `KUMI-0004`, `WWW-Authenticate: Bearer error="insufficient_scope"` |
| tenant do `tid` não configurado | 401 `KUMI-0013` (do `kumi-tenancy`) |
| JWKS indisponível | 503 `KUMI-0015` |

## Configuração

| Variável | Padrão | Uso |
|---|---|---|
| `AUTH_JWKS_URL` | — | obrigatória |
| `AUTH_ISSUER` | — | obrigatória |
| `AUTH_AUDIENCE` | — | obrigatória (no perfil `external`, pode faltar se `AUTH_SCOPE_PREFIX` estiver definido) |
| `AUTH_LEEWAY` | `30s` | folga de relógio |
| `AUTH_JWKS_REFRESH_EVERY` | `10m` | idade máxima do cache |
| `AUTH_JWKS_MIN_REFRESH_WAIT` | `30s` | intervalo mínimo entre buscas por `kid` desconhecido |
| `AUTH_PROFILE` | `kumi` | `kumi` ou `external` |
| `AUTH_TENANT_CLAIM` | `tid` | só `external`: claim de topo com o UUID do tenant |
| `AUTH_SCOPE_CLAIMS` | `scope` | só `external`: claims de escopo, separadas por vírgula |
| `AUTH_SCOPE_PREFIX` | — | só `external`: prefixo exigido e removido dos escopos |
| `AUTH_EXTERNAL_SHARED_TENANCY` | `false` | só `external`: aceita vários tenants de um emissor externo |

No perfil `kumi`, definir qualquer variável marcada "só `external`" é erro de configuração.

`make test-integration` sobe um Redpanda (testcontainers) para o teste da rotação e um Keycloak (testcontainers) para o teste do emissor externo.

## Emissor externo (BYOC)

Um cliente que roda Kura, Nagare ou Torii sozinho, sem o Hashira, valida tokens do próprio IdP (Keycloak, Auth0, Entra ID, Cognito) com `AUTH_PROFILE=external` (ADR-0024). Hashira, Kanri e Kagi seguem só com `kumi`.

O que muda em relação ao `kumi`:

- Algoritmos: `RS256` e `PS256` (RSA de 2048 bits ou mais), `ES256`, `ES384` e `EdDSA`. `none` e `HS*` continuam recusados.
- `kid` opaco: não há o formato `<tid>-v<n>`, nem a amarração da chave ao tenant. Por isso o modo padrão é um tenant só.
- Tenant: lido de `AUTH_TENANT_CLAIM` (UUID na raiz do token).
- Escopos: a união, sem repetição, de cada claim de `AUTH_SCOPE_CLAIMS`, que pode ser texto separado por espaço ou lista. Com `AUTH_SCOPE_PREFIX`, só ficam os escopos com o prefixo, já sem ele.
- `ClientID`: `client_id`, depois `azp`, depois `appid`.
- Sem `kagi.key.rotated`: não ligue o `rotation.Watcher`.

O serviço tem de escolher como trata o tenant, ou não sobe:

- **Tenant único (padrão).** Com `TENANCY_MODE=single`, todo token vale para `TENANCY_TENANT_ID`. Um token sem a claim de tenant recebe esse tenant; um token com outro tenant é recusado (`KUMI-0002`).
- **Compartilhado (`AUTH_EXTERNAL_SHARED_TENANCY=true`).** O tenant vem só da claim, e a claim é obrigatória. Como nada amarra a chave ao tenant, quem emite tokens no IdP pode emitir para qualquer tenant: use só se o IdP é do próprio operador e controla essa claim. Não combina com tenant único.

`NewVerifierFromConfig` só monta o modo compartilhado. Para tenant único, o bloco junta as opções:

```go
cfg, err := config.Load[auth.Config]()
keys := auth.NewRemoteKeySet(cfg.JWKSURL, auth.WithRefresh(cfg.JWKSRefreshEvery, cfg.JWKSMinRefreshWait))
opts := append(cfg.BuildVerifierOptions(), auth.WithSingleTenant(tenantID))
verifier, err := auth.NewVerifier(keys, cfg.Issuer, cfg.Audience, cfg.Leeway, opts...)
```

`WithSingleTenant` não faz nada no perfil `kumi`, então o mesmo código serve aos dois perfis.

Exemplos (`TENANCY_MODE=single` em todos):

| IdP | Variáveis |
|---|---|
| Keycloak | `AUTH_ISSUER=https://<host>/realms/<realm>`, `AUTH_JWKS_URL=<issuer>/protocol/openid-connect/certs`, `AUTH_AUDIENCE=kura` (mapper de audience no client) |
| Auth0 | `AUTH_ISSUER=https://<tenant>.auth0.com/`, `AUTH_JWKS_URL=<issuer>.well-known/jwks.json`, `AUTH_AUDIENCE=<identifier da API>`; `AUTH_SCOPE_CLAIMS=scope,permissions` com RBAC ligado |
| Entra ID | `AUTH_ISSUER=https://login.microsoftonline.com/<tenant>/v2.0`, `AUTH_JWKS_URL=https://login.microsoftonline.com/<tenant>/discovery/v2.0/keys`, `AUTH_AUDIENCE=<application ID URI>`, `AUTH_SCOPE_CLAIMS=scp,roles`; o `tid` do Entra é o diretório, não o tenant Kumi: aponte `AUTH_TENANT_CLAIM` para uma claim própria ou deixe o tenant único preencher |
| Cognito | `AUTH_ISSUER=https://cognito-idp.<região>.amazonaws.com/<pool>`, `AUTH_JWKS_URL=<issuer>/.well-known/jwks.json`, `AUTH_SCOPE_PREFIX=<resource server>/` e sem `AUTH_AUDIENCE`: o access token do Cognito não traz `aud`, e o prefixo do resource server faz esse papel |

O teste `go/auth/keycloak_integration_test.go` (tag `integration`) sobe um Keycloak com dois realms e confere o modo de tenant único com chave RS256 e `kid` opaco, escopos, e a recusa de tokens do outro realm e do perfil `kumi`.

Testes de serviço: `github.com/kumi-blocks/libs/kumi-testkit/go/authtest` assina tokens reais e devolve um `Verifier` com a chave de teste. Em dev local, o emissor é o `tools/dev-issuer`.

## Java (`java/`)

`tech.kumi:kumi-auth-spring-boot-starter`, mesmo contrato do Go, sem biblioteca JOSE: a assinatura é verificada com a JDK (`Ed25519`, `SHA256withECDSAinP1363Format`, `SHA384withECDSAinP1363Format`, `SHA256withRSA` e `RSASSA-PSS`).

| Classe | Papel |
|---|---|
| `TokenVerifier` | perfil `kumi`: só EdDSA e ES256; perfil `external`: as mesmas regras do Go (RS256, PS256, ES384, `kid` opaco, claims configuráveis); `crit` recusado, `exp` obrigatório, `iss` exato, `aud` contém, `nbf`/`iat` com leeway, `tid` UUID não nulo; falha é `KUMI-0002`, JWKS fora do ar é `KUMI-0015` |
| `JwksClientAdapter` (`IJwksClientPort`) | mesmo cache do Go: busca preguiçosa, refresh a cada `AUTH_JWKS_REFRESH_EVERY` ou em kid desconhecido limitado por `AUTH_JWKS_MIN_REFRESH_WAIT` (1s até a primeira busca dar certo), mantém as chaves antigas se o refresh falha, `invalidate()` |
| `RoutePolicy` | `"<MÉTODO> <padrão Spring>"` → `recurso:ação`, negação por padrão, rotas só autenticadas |
| `AuthInterceptor` | token → política → (o `TenantInterceptor` do `kumi-tenancy` roda depois); `WWW-Authenticate` igual ao Go |
| `AuthContext` | claims da requisição atual |
| `KeyRotationWatcher` | com `KAFKA_BROKERS` definido, lê `AUTH_ROTATION_TOPIC` (padrão `kagi.key.v1`) sem grupo, a partir do fim, e chama `invalidate()` em `kagi.key.rotated` (ou `.vN`), como o watcher Go |

O serviço declara um bean `RoutePolicy`; sem ele, toda rota é negada. As variáveis `AUTH_*` são as mesmas do Go; no perfil `external`, a auto-configuração usa o `TenancyConfig` do `kumi-tenancy` para o tenant único (`TENANCY_MODE=single`). Os testes rodam todos os casos de `conformance/tokens.yaml` e `conformance/external-tokens.yaml`. Ainda não existem no Java os interceptors gRPC: nenhum serviço Java expõe gRPC por enquanto.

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
