# kumi-auth

Validação local do access token da Kumi e autorização por `resource:action`. O serviço não chama o emissor a cada requisição: busca o JWKS, guarda em cache e confere a assinatura em memória.

Serve a borda de todo serviço da Kumi: é por ela que cada produto confere o access token emitido pelo Kagi.

## Objetivo

Toda requisição é autenticada e autorizada do mesmo jeito em todos os serviços, sem chamar o emissor a cada requisição, e um token revogado ou uma chave girada vale em segundos.

## Pacotes

Pacotes: `github.com/kumi-blocks/libs/kumi-auth/go/auth` (verificação, escopos, HTTP), `github.com/kumi-blocks/libs/kumi-auth/go/grpcauth` (interceptors gRPC), `github.com/kumi-blocks/libs/kumi-auth/go/rotation` (nova busca do JWKS por evento), `github.com/kumi-blocks/libs/kumi-auth/go/revocation` (revogação imediata por evento), `github.com/kumi-blocks/libs/kumi-auth/go/guard` (tudo isso montado de uma vez, para um serviço), `github.com/kumi-blocks/libs/kumi-auth/go/accessmatrix` (a matriz de rota por quem chama, em arquivo) e `github.com/kumi-blocks/libs/kumi-auth/go/serviceclient` (um serviço que chama outro com a própria chave). Usa `github.com/go-jose/go-jose/v4`.

## Token

Um formato de token só, o access token emitido pelo Casdoor com o Kagi (ADR-0031). Não há perfil para token de outro emissor: o IdP do cliente entra por federação no nosso IdP.

- Algoritmo aceito: só `ES256`. `EdDSA`, `none`, `HS*`, `RS*` e qualquer outro são recusados antes de olhar a chave, mesmo que a chave esteja no JWKS. O cabeçalho `typ` precisa ser `at+jwt` (RFC 9068; aceita também `application/at+jwt`), para que um id token ou outro JWT assinado pela mesma chave nunca passe como access token. `crit` é recusado, e `jku`, `x5u`, `jwk` e `x5c` são ignorados. O `kid` é obrigatório e opaco: precisa existir no JWKS, e a chave precisa ser do tipo do `alg` (e, se o JWK declarar, `use: sig` e o mesmo `alg`). O `kid` não carrega o tenant: uma chave só assina todos os tenants.
- Claims: `iss` igual a `AUTH_ISSUER`; `aud` contendo `AUTH_AUDIENCE`; `exp` e `iat` obrigatórios (a revogação depende do `iat`); `nbf` respeitado; folga de `AUTH_LEEWAY` (padrão `30s`, máximo `5m`).
- `Claims`: `TenantID` (claim `tid`, UUID, obrigatório), `Subject` (`sub`), `ClientID` (`client_id`), `Scopes` (`scope`, separado por espaço), `Caller` (`kumi_caller`, ADR 42, obrigatório: sem a claim, ou com um valor desconhecido, o token é recusado), `AuthMethods` (`amr`, RFC 8176; ausente em token de app), `MFAPolicy` (`kumi_mfa`, `required` ou `optional`, assinada pelo Kagi com a política de segundo fator do tenant), `AuthTime` (`auth_time`, quando a pessoa se autenticou; zero se ausente), `Issuer`, `IssuedAt` (`iat`), `ExpiresAt`. `Claims.HasMFA()` diz se o `amr` traz `mfa`; `Claims.IsMFAOptional()` diz se `kumi_mfa` é `optional`; `Claims.HasFreshMFA()` diz se há `mfa` no `amr` e o `auth_time` é recente, pelo relógio e pela folga do `Verifier` que conferiu o token.
- Token vinculado a uma chave DPoP (`cnf.jkt`, RFC 9449) só passa por `VerifyRequest`, com a prova da requisição. `Verify` e `VerifyAuthorization` (usados pelo gRPC) recusam token vinculado e o esquema `DPoP`.

## DPoP e permissões de dinheiro (ADR 16, ADR 32)

`auth.MoneyPermissions` (`kura:transactions:write`, `kura:transactions:reverse`, `kura:holds:write`) é a lista que o Kagi também usa para recusar emiti-las sem DPoP. A `RoutePolicy` já marca essas permissões; `policy.WithMoneyPermissions(...)` soma outras do produto. Uma rota de dinheiro exige:

- token vinculado (`cnf.jkt`) com o esquema `Authorization: DPoP <token>` e uma prova válida no header `DPoP`;
- em token de pessoa (`kumi_caller` `person` ou `operator`), `mfa` no `amr`, a menos que o token traga `kumi_mfa: optional` (o tenant desligou o segundo fator, ADR 32). Com `kumi_mfa: required`, sem a claim ou com outro valor, a regra vale. A ausência do `amr` nunca dispensa nada: quem diz se há uma pessoa é o `kumi_caller`. Token de app não tem segundo fator. O DPoP continua obrigatório em todos os casos.

A prova (`ProofVerifier.Check`): `typ` `dpop+jwt`, `alg` só `ES256`, `jwk` pública P-256 no cabeçalho, thumbprint (RFC 7638) igual ao `cnf.jkt`, `htm` igual ao método, `htu` igual à URL sem query e fragmento, `ath` igual ao SHA-256 do token, `iat` a no máximo `AUTH_DPOP_WINDOW` (padrão `60s`, máximo `5m`) do relógio e `jti` de até 256 caracteres. A origem do `htu` precisa estar em `AUTH_DPOP_ORIGINS`; sem a variável, precisa ter o `Host` da requisição. Cada prova fica guardada em memória, por réplica, pelo tempo em que seria aceita: a segunda vez responde 401. Sem nonce.

O middleware cria o `ProofVerifier` com o padrão. Para configurar:

```go
proofs, err := auth.NewProofVerifier(cfg.ReadProofConfig())
authenticate := auth.NewMiddleware(verifier, policy, tenantResolver, logger, auth.WithProofVerifier(proofs))
```

`auth.ReadProvenKey(ctx)` devolve o thumbprint da chave provada na requisição (vazio para token portador).

## Marcas de segundo fator nos escopos (ADR 40)

`auth.NewRoutePolicyFromOpenAPI` lê as marcas do bloco `x-kumi-scopes` do contrato, e a `RoutePolicy` impõe duas em toda rota do escopo marcado. O produto não chama nada além disso:

| Marca | Pessoa | App ou serviço | Tenant com MFA opcional |
|---|---|---|---|
| `step_up` (`auth.MarkStepUp`) | `mfa` no `amr` | passa | dispensada |
| `fresh_mfa` (`auth.MarkFreshMFA`) | `mfa` no `amr` e `auth_time` de até 10 minutos (`auth.FreshMFAMaxAge`) | o contrato não aceita em `callers` | não dispensa |

- A pessoa que não passa recebe 401 `KUMI-0002` com `error="insufficient_user_authentication"` e `max_age=600` (RFC 9470).
- `AUTH_LEEWAY` vale para os dois lados do `auth_time`, como para `exp` e `nbf`: com a folga padrão, passa até 10min30s atrás e até 30s no futuro. Sem `auth_time`, não é recente.
- Com as duas marcas no mesmo escopo, vale `fresh_mfa`. Num escopo de dinheiro, a marca se soma à regra acima.
- `money` aplica a regra de dinheiro da seção acima, e `separated` não muda nada aqui: tira o escopo dos perfis de sistema do Kagi. Uma marca desconhecida faz a partida falhar, para um erro de digitação não abrir o escopo.
- `policy.ReadRoute(padrão)` devolve `StepUp` e `FreshMFA`. O teste de conformidade de cada produto usa `authtest.FindUnchallengedRoutes` do `kumi-testkit`.

## Quem pode chamar cada rota (ADR 42)

Cada escopo do `x-kumi-scopes` declara quem chama e sobre quem age, e a `RoutePolicy` impõe. O serviço não compara `amr`, `client_id` nem o tenant da plataforma.

```yaml
x-kumi-scopes:
  scopes:
    - {name: "kura:transactions:write", callers: [person, app], tenant: own, marks: [money]}
    - {name: "kanri:tenants:lifecycle", callers: [operator], tenant: customers, marks: [fresh_mfa]}
    - {name: "kagi:tenants:apply", callers: ["service:kanri"], tenant: customers}
```

| Campo | Valores |
|---|---|
| `callers` | `person`, `app`, `operator`, `service:<nome>` (minúsculas, até 32 caracteres) |
| `tenant` | `own` (o do token; um serviço só o recebe pela conexão que o cliente criou, ADR 43), `customers` (o registro de controle de outros tenants, só no SaaS), `installation` (o que é da instalação) |
| `grants` | ausente, `credential` ou `invitation` |

Uma operação sem escopo declara `x-kumi-open: {class, reason}`: `public` (`security: []`, fora do middleware), `token` (`bearerAuth: []`, qualquer token válido) ou `console` (outro esquema, a asserção do console, conferida pelo próprio serviço).

**Quem chama** vem da claim `kumi_caller`, assinada pelo Kagi. O operador conta também como `person`, porque é uma pessoa no próprio tenant. Um token sem a claim, ou com um valor desconhecido, recebe 401 em qualquer rota que peça token.

**O que a partida confere**, com a rota ou o escopo e o conserto na mensagem:

1. `own` só aceita `person`, `app` e `service:<nome>`, e com um serviço não tem `grants`; `customers`, só `operator` e `service:<nome>`; `installation`, só `operator`.
2. `customers` não tem `grants: credential`, e a resposta das suas rotas não tem campo de texto que termine em `password`, `passphrase`, `secret`, `credential`, `link`, `url` ou `token`.
3. `grants` pede `step_up` ou `fresh_mfa`; com `operator`, `fresh_mfa`. `fresh_mfa` pede uma pessoa, então não convive com `app` nem com serviço.
4. Uma rota `own` ou `token` não recebe `tenant_id` no caminho, nos parâmetros nem no corpo.
5. Toda rota tem um escopo declarado ou `x-kumi-open` com motivo, e todo escopo tem rota.
6. Um campo ou uma marca desconhecida no escopo é erro.
7. Se um escopo `own` aceita `service:<nome>`, cada operação dele, de qualquer método, diz em `x-kumi-service` por que a resposta não dá dado do cliente ao serviço, e nenhuma é `x-kumi-audit: sensitive`. Um motivo vazio não vale, e a extensão em qualquer outra operação é erro. A lib confere que o motivo existe, não que é verdade: isso é da revisão do contrato e de um teste do produto.

**Ordem na requisição**: assinatura, audiência e validade; quem chama; escopo; segundo fator; tenant e rate limit. A regra da rota é resolvida na partida: por requisição há uma leitura do mapa pelo padrão e comparações em memória, sem alocação (`go test ./auth -run '^$' -bench AuthorizeMoneyRoute -benchmem`).

**Instalação**: um contrato com escopo `customers` exige `KUMI_INSTALLATION` (`auth.Config.Installation`) e `auth.NewInstallationPolicyFromOpenAPI(contrato, instalação, esquemas...)`. Em `byoc`, essas rotas saem da política: `policy.IsAbsent(padrão)` diz ao router para não as registrar, e uma que ficar registrada responde 404. `auth.CheckServices(instalação, serviços, escopos)` recusa a partida quando há um serviço configurado que nenhum escopo da instalação aceita. Rotas fora do contrato entram com `policy.AddOpenRoutes(...)`, com classe e motivo.

**Recusa**: `auth.ReadDenialReason(err)` responde `caller`, `scope` ou `second_factor`. O motivo está no log, no registro de acesso (`kumi.access.denial`, com `kumi.caller` e, numa rota `customers`, o tenant do caminho em `kumi.access.target_tenant`) e na métrica `kumi.auth.denials`, por `kumi.denial.reason` e `kumi.caller` (só o tipo, sem o nome do serviço).

**Sem `callers` e `tenant` nada sobe**: vale para todo escopo do contrato e para a política montada em código. `auth.NewRoutePolicy(map[padrão]auth.Scope)` serve a quem não tem contrato OpenAPI, como um serviço gRPC: cada rota leva o `auth.Scope` que o contrato declararia, com as mesmas regras. Um escopo `customers` precisa de contrato, porque as rotas dele dependem da instalação.

**Matriz**: `accessmatrix.Encode(policy)` escreve um CSV estável, uma linha por rota e quem chama, para versionar ao lado do contrato. `accessmatrix.Compare(antes, depois)` separa o que abriu (`Widened`) do que fechou (`Narrowed`); na dúvida, abriu. `accessmatrix.CompareContracts` faz o mesmo a partir de dois contratos OpenAPI, e o comando `cmd/access-compare` o imprime para o `openapi-publish`. O teste do serviço usa `authtest.CheckMatrixFile`, `authtest.FindUndeniedRoutes` e `authtest.FindCallerChecks` do `kumi-testkit`.

## Um serviço que chama outro (ADR 42)

`serviceclient` pega no Kagi o access token de um serviço, com `private_key_jwt` assinado por um anel do `kumi-keys`. Não há segredo compartilhado.

```go
ring, err := serviceclient.NewRing(signer, "kanri-client")
err = ring.Ensure(ctx)
mux.Handle("GET /.well-known/jwks.json", ring.NewJWKSHandler(logger))
client, err := serviceclient.NewClient(serviceclient.Config{
	ClientID: cfg.ClientID, Issuer: cfg.Auth.Issuer, TokenURL: cfg.TokenURL, Audience: "kagi", Scopes: []string{"kagi:tenants:apply"},
}, ring, serviceclient.WithTransport(app.NewTracedTransport(http.DefaultTransport)))
kagi, err := client.NewHTTPClient(cfg.KagiURL)
```

- O token fica em memória e é trocado em segundo plano, a partir de 30 segundos antes de vencer: quem tem um token válido nunca espera o Kagi. Se ele não responder, o atual serve até vencer, e o log avisa (`WithLogger`). Um 401 do serviço chamado descarta o token.
- Espera pelo Kagi só quem ainda não tem token, ou deixou o último vencer sem uso. Há um pedido por app de cada vez, e quem chega junto espera o mesmo. Depois de uma falha, o cliente só pergunta de novo 1 segundo depois.
- O `http.Client` só fala com a origem informada, para o token nunca sair para outro endereço.
- `WithTransport` vale para o pedido do token e para as chamadas: com o `app.NewTracedTransport` do `kumi-runtime`, os dois ficam no trace de quem chamou.
- Uma versão nova do anel entra no JWKS na hora e só assina depois de `serviceclient.PublishDelay` (5 minutos).
- `ring.SignAssertion` serve a quem monta o próprio pedido, como o login do console.

**Agir por um cliente (ADR 43, seção 7).** Com `TenantApp` no lugar de `ClientID`, há um token por tenant, da conexão que cada cliente criou. O tenant vem do `kumi-tenancy` no contexto da requisição, e sem ele a chamada falha:

```go
client, err := serviceclient.NewClient(serviceclient.Config{
	TenantApp: "kura-connection", Issuer: cfg.Auth.Issuer, TokenURL: cfg.TokenURL, TokenProofURL: cfg.TokenProofURL,
	Audience: "mamori", Scopes: []string{"mamori:decisions:write"}, DPoP: true,
}, ring, serviceclient.WithLogger(logger))
```

- `DPoP: true` prende os tokens a uma chave que nasce com o processo e nunca sai dele, e assina uma prova por requisição. Um escopo `money` exige isso. Um token que o Kagi não prendeu é recusado.
- `TokenProofURL` é o endereço público do token no Kagi, que ele confere na prova. Só é preciso quando `TokenURL` é outro, como o de dentro do cluster.
- `auth.ReadCallingService(ctx)` devolve, no serviço chamado, o nome do serviço que chamou.

## JWKS

`NewRemoteKeySet(url)` busca o JWKS na primeira requisição e de novo quando passa `AUTH_JWKS_REFRESH_EVERY` (padrão `10m`) ou quando chega um `kid` desconhecido, no máximo uma vez a cada `AUTH_JWKS_MIN_REFRESH_WAIT` (padrão `30s`; 1s enquanto nunca conseguiu buscar). Falha de busca mantém as chaves anteriores. Sem nenhuma chave obtida, a resposta é `503 KUMI-0015`. `NewStaticKeySet(keys...)` serve para testes. `RemoteKeySet.Invalidate()` descarta as chaves em cache: a próxima requisição busca o JWKS de novo, e uma chave que saiu do JWKS deixa de valer na hora (se o emissor estiver fora do ar nesse momento, a resposta é 503 até a busca voltar). `RemoteKeySet.Refresh(ctx)` busca o JWKS sem segurar o cache: as verificações seguem com as chaves atuais enquanto a busca roda, e uma falha mantém as chaves. Chame em segundo plano e a cada rotação, para a verificação nunca esperar o emissor.

## Rotação de chave (`kagi.key.rotated.v1`)

O Kagi publica `kagi.key.rotated.v1` (`rotation.EventType`; o watcher aceita qualquer major da família, nunca o nome sem versão, que o relay recusa) no tópico `kagi.key.v1`, em CloudEvents, quando gira a chave; na rotação de emergência, o `kid` comprometido já saiu do JWKS. Cada réplica chama `RemoteKeySet.Refresh`: o cache só é trocado quando a busca termina, para não responder 503 se o emissor estiver lento (ADR `03`, D7). O teste de integração usa um evento falso no Redpanda do `kumi-testkit`.

- `rotation.NewWatcher(rotation.WatcherConfig{Brokers: ...}, keys)` é um componente (`Name`/`Run`) para o `app.AddWorker`. Lê **sem consumer group**, a partir do fim do tópico: toda réplica recebe todo evento e busca o JWKS de novo. Um consumer group entregaria cada evento a uma réplica só. Eventos perdidos enquanto o processo estava fora não importam: ao subir, o cache começa vazio.
- `rotation.NewHandler(keys, logger)` devolve um `consumer.Handler` do `kumi-events`, para um serviço que já consome esse tópico (ignora outros tipos).
- `rotation.BuildRecord(...)` monta o registro que o Kagi deve publicar, para fakes e testes.

## Revogação imediata (`kagi.access.revoked.v1`)

O access token dura 5 minutos. Para valer antes disso, o Kagi publica `kagi.access.revoked.v1` (`revocation.EventType`; o watcher aceita qualquer major da família, nunca o nome sem versão, que o relay recusa) no tópico `kagi.access.v1`, em CloudEvents com a extensão `tenantid`, quando desativa um app ou usuário, reseta o MFA ou suspende o tenant (ADR 03, item 6; nome pelo ADR 25). O Kagi usa as constantes deste pacote, então os dois lados mudam juntos. O payload:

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

## Montar tudo num serviço (`guard`)

`guard.New` monta, a partir da configuração, o `Verifier` com as chaves, as revogações, as origens do DPoP e os proxies confiáveis, e os watchers da revogação e da rotação. É um componente só, com a própria prontidão:

```go
g, err := guard.New(guard.Config{Auth: cfg.Auth, Revocation: cfg.Revocation, Brokers: cfg.KafkaBrokers}, a.Logger())
a.AddAPI(g)
a.AddReadinessCheck(g.Name(), g.Ready)
authenticate := auth.NewMiddleware(g.Verifier(), policy, tenantResolver, logger)
```

Os brokers são os de `AUTH_REVOCATION_BROKERS` ou, sem eles, os do serviço; sem nenhum, `New` falha. A réplica só fica pronta depois de ler as revogações do `lookback` (ADR 03, D2), então o tópico `kagi.access.v1` precisa existir antes dos serviços. O emissor, que tem as chaves no próprio processo, passa `guard.WithKeySet(keys)` no lugar de `AUTH_JWKS_URL`.

## gRPC

`grpcauth.UnaryServerInterceptor(verifier, policy, resolver, logger)` e `grpcauth.StreamServerInterceptor(...)` fazem a mesma checagem do HTTP: token do metadata `authorization` (`Bearer ...`), permissão da `RoutePolicy` chaveada pelo nome completo do método (`/pacote.Servico/Metodo`), tenant no contexto (no stream, `ServerStream.Context()` já traz claims e tenant). Erro: `google.rpc.Status` com o código gRPC do catálogo e `ErrorInfo{reason: "<KUMI-NNNN>", domain: "kumi.dev"}` (ADR-0003): `Unauthenticated` para `KUMI-0002`/`KUMI-0013`, `PermissionDenied` para `KUMI-0004`, `Unavailable` para `KUMI-0015`.

## Conformance

`conformance/tokens.yaml` traz os casos como dados, para qualquer implementação rodar os mesmos: JWKS público, `issuer`, `audience`, `leeway` e o instante `now`; cada token com o resultado esperado (claims ou o código `KUMI-*`); casos de `scope` × permissão exigida; formatos de permissão válidos e inválidos; nas seções `marks` e `callers`, tokens contra uma rota com cada marca e com cada declaração de `callers` e `tenant`, com o status e o `WWW-Authenticate` esperados; e, na seção `revocation`, revogações a registrar no instante `now` com o `lookback` e os tokens que elas recusam ou deixam passar (rodados em `go/revocation`). Os tokens são gerados com chaves derivadas de sementes fixas por `go test ./auth -run TestConformanceTokens -update` (em `go/`) e conferidos pelo mesmo teste sem `-update`.

## Autorização

`Permission` é `recurso:ação` em minúsculas, com o recurso podendo ter partes (`kura:transactions:write`). Sem curinga: o token precisa trazer o escopo exato. `Require(ctx, p)` e `Claims.Allows(p)` negam por padrão. `RoutePolicy` mapeia o padrão do `http.ServeMux` (`r.Pattern`, ex. `POST /v1/transactions`) para a permissão; padrão sem entrada responde 403. Uma rota `x-kumi-open` da classe `token`, no contrato ou em `policy.AddOpenRoutes`, só exige token válido (útil para o 404 genérico).

O mapa sai do contrato do produto, não de tabela escrita à mão: `auth.NewRoutePolicyFromOpenAPI(spec, "bearerAuth")` lê o OpenAPI (JSON ou YAML) e monta a `RoutePolicy` com o padrão `"<MÉTODO> <path>"` de cada operação. Toda operação precisa nomear exatamente um escopo do esquema, na própria `security` ou no `security` do documento, ou declarar `x-kumi-open`; operação sem nenhum dos dois, com mais de um escopo ou com permissão malformada faz a partida falhar.

A política guarda também o `operationId` de cada operação, que o registro de acesso leva como `route` (ADR 23).

O registro de acesso (`accessaudit.NewRecorder`) aceita `RecorderConfig.Enabled`, chamado a cada requisição com o tenant: onde a trilha está desligada, nada é registrado, nem a negação (ADR 41). Um serviço que tem o registro de tenants passa `func(tid ids.UUID) bool { return reg.Admits(tid, "kiroku", clk.Now()) }`; sem o campo, registra para todos.

O registro leva o padrão da rota em `http.route` (quando a requisição casou com uma) e o caminho pedido em `url.path`. O que vem de quem chama (`url.path`, `http.method`, `client.ip`, `error.code`, `sub`, `client_id`, `jti`) é sempre UTF-8 válido, sem caractere de controle e com limite: 1024 bytes no caminho, 255 nos ids, 64 no IP e no código, 32 no método. Um byte que não pode ficar vira `%XX`, e um texto cortado termina em `…`.

## HTTP

```go
cfg, err := config.Load[auth.Config]()
verifier, err := auth.NewVerifierFromConfig(cfg)
policy, err := auth.NewRoutePolicyFromOpenAPI(contract, "bearerAuth")
authenticate := auth.NewMiddleware(verifier, policy, tenantResolver, logger)
mux.Handle("POST /v1/transactions", authenticate(handler))
```

O `Verifier` leva também `AUTH_DPOP_ORIGINS`, `AUTH_DPOP_WINDOW` e `AUTH_TRUSTED_PROXIES` quando vem de `NewVerifierFromConfig`, de `NewVerifierWithKeys` ou do `guard`, e o middleware os usa sem outra opção. `auth.ReadClientIP(ctx)` devolve, no handler, o IP que o registro de acesso leva: use-o no `client_ip` dos fatos de auditoria. Ele serve só para registro, nunca para decidir acesso (ADR 01).

O middleware precisa rodar dentro do `ServeMux` (para ver `r.Pattern`). Ordem fixa: token (e a prova DPoP, quando o token é vinculado), quem chama, escopo e segundo fator da rota, tenant (`kumi-tenancy`) e rate limit do plano. O rate limit entra com `auth.WithRateLimit(ratelimit.NewMiddleware(...))` (`kumi-ratelimit`) e só roda para requisição com token, escopo e tenant válidos. Respostas `application/problem+json`:

| Caso | Resposta |
|---|---|
| token vinculado sem prova, com `Bearer`, ou prova inválida, repetida ou de outra URL | 401 `KUMI-0002`, `WWW-Authenticate: DPoP error="invalid_dpop_proof", algs="ES256"` (ou `invalid_token` para o esquema errado) |
| rota de dinheiro com token portador | 401 `KUMI-0002`, `WWW-Authenticate: DPoP error="invalid_token", algs="ES256"` |
| rota de dinheiro com token de pessoa sem `mfa` no `amr` e sem `kumi_mfa: optional` | 401 `KUMI-0002`, `WWW-Authenticate: DPoP error="insufficient_user_authentication", algs="ES256"` (RFC 9470) |
| escopo com `step_up` ou `fresh_mfa` e pessoa sem o segundo fator que a marca pede | 401 `KUMI-0002`, `WWW-Authenticate: Bearer error="insufficient_user_authentication", max_age=600` (com token vinculado, `DPoP error="insufficient_user_authentication", algs="ES256", max_age=600`) |
| sem `Authorization: Bearer`, token malformado, assinatura inválida, algoritmo não aceito, `kid` desconhecido, expirado, `iss`/`aud` errados, sem `tid`, token revogado | 401 `KUMI-0002`, `WWW-Authenticate: Bearer error="invalid_token"` |
| token sem `kumi_caller`, ou com valor desconhecido | 401 `KUMI-0002`, `WWW-Authenticate: Bearer error="invalid_token"` |
| quem chama não está em `callers`, falta escopo ou rota sem política | 403 `KUMI-0004`, `WWW-Authenticate: Bearer error="insufficient_scope"` |
| tenant do `tid` não configurado | 401 `KUMI-0013` (do `kumi-tenancy`) |
| JWKS indisponível | 503 `KUMI-0015` |
| acima do rate limit do plano | 429 `KUMI-0012`, com `Retry-After` (do `kumi-ratelimit`) |

## Configuração

| Variável | Padrão | Uso |
|---|---|---|
| `AUTH_JWKS_URL` | — | obrigatória |
| `AUTH_ISSUER` | — | obrigatória |
| `AUTH_AUDIENCE` | — | obrigatória |
| `AUTH_LEEWAY` | `30s` | folga de relógio |
| `AUTH_JWKS_REFRESH_EVERY` | `10m` | idade máxima do cache |
| `AUTH_JWKS_MIN_REFRESH_WAIT` | `30s` | intervalo mínimo entre buscas por `kid` desconhecido |
| `AUTH_DPOP_ORIGINS` | — | origens públicas aceitas no `htu` da prova DPoP, separadas por vírgula; sem ela, vale o `Host` |
| `AUTH_DPOP_WINDOW` | `60s` | distância máxima do `iat` da prova ao relógio, para os dois lados (máximo `5m`) |
| `AUTH_TRUSTED_PROXIES` | — | CIDRs ou endereços dos proxies na frente do serviço, separados por vírgula: o IP de quem chama é o primeiro do `X-Forwarded-For`, da direita para a esquerda, que não é um deles. Sem ela, vale o endereço da conexão |
| `KUMI_INSTALLATION` | — | `saas` ou `byoc`; obrigatória com escopos `customers` |
| `AUTH_REVOCATION_BROKERS` | — | brokers do tópico das revogações; no `guard`, sem ela, valem os do serviço |
| `AUTH_REVOCATION_TOPIC` | `kagi.access.v1` | tópico das revogações |
| `AUTH_REVOCATION_LOOKBACK` | `20m` | quanto o watcher relê ao subir e quanto cada revogação fica guardada |

`make test-integration` sobe um Redpanda (testcontainers) para os testes da rotação, da revogação e do `guard`.

Testes de serviço: `github.com/kumi-blocks/libs/kumi-testkit/go/authtest` assina tokens reais e devolve um `Verifier` com a chave de teste.

## Testar

Dentro desta pasta:

```bash
make test               # unitários, com -race
make lint
make test-integration   # Redpanda por Testcontainers, para rotação e revogação
```

A suíte `conformance/` é um módulo à parte, com os casos de `conformance/tokens.yaml`.

O módulo é `github.com/kumi-blocks/libs/kumi-auth/go`. Um serviço o usa por `replace` para um checkout do `libs` ao lado dele, e os módulos irmãos deste repositório se acham do mesmo jeito. O [README da raiz](../README.md) explica os módulos e as versões.

## ADRs

- [02: Validação única, quem valida o quê no controle de acesso](https://github.com/kumi-blocks/architecture/blob/develop/adr/02-validacao-unica.md)
- [03: Segurança do token de acesso](https://github.com/kumi-blocks/architecture/blob/develop/adr/03-seguranca-do-token.md)
- [16: Rotação, audiência por recurso, DPoP e MFA nos escopos de dinheiro](https://github.com/kumi-blocks/architecture/blob/develop/adr/16-seguranca-do-token-rotacao-audiencia-dpop-mfa.md)
- [27: Quem é a pessoa, no token e na trilha de auditoria](https://github.com/kumi-blocks/architecture/blob/develop/adr/27-quem-e-a-pessoa-no-token-e-na-trilha.md)
- [31: O Kagi construído sobre o código do Casdoor](https://github.com/kumi-blocks/architecture/blob/develop/adr/31-kagi-construido-sobre-o-casdoor.md)
- [32: Escopos, profiles e áreas do console](https://github.com/kumi-blocks/architecture/blob/develop/adr/32-escopos-perfis-e-areas-do-console.md)
- [40: MFA recente em contrato, planos e licenças, imposta pela API](https://github.com/kumi-blocks/architecture/blob/develop/adr/40-mfa-recente-imposta-pela-api.md)
- [23: Kiroku, a trilha de auditoria do cliente](https://github.com/kumi-blocks/architecture/blob/develop/adr/23-kiroku-trilha-de-auditoria-do-cliente.md)
- [25: Correções do Kiroku: revogação, ator de app, produto contratado e rota](https://github.com/kumi-blocks/architecture/blob/develop/adr/25-correcoes-do-kiroku-revogacao-ator-de-app-produto-contratado.md)
- [41: Nagare e Kiroku são extensões que o cliente liga e desliga](https://github.com/kumi-blocks/architecture/blob/develop/adr/41-nagare-e-kiroku-sao-extensoes.md)
- [42: Um padrão único de acesso: quem pode chamar, sobre o tenant de quem e em qual instalação](https://github.com/kumi-blocks/architecture/blob/develop/adr/42-padrao-unico-de-acesso.md)
