# kumi-openapi

OpenAPI dos serviços Kumi feitos code-first com huma (ADR `10-documentacao-de-api`). Módulo `github.com/kumi-blocks/libs/kumi-openapi/go`, com dois pacotes:

| Pacote | O que faz |
|---|---|
| `apidocs` | serve o spec que o binário gera e um Swagger UI embutido (`go:embed`), na rota do próprio serviço, sem CDN |
| `apierr` | leva o catálogo de erros do `kumi-core/errs` para o huma: respostas `application/problem+json` (RFC 9457) com `code`, códigos por rota e status no spec e o teste de contrato |

O catálogo de erros é um só, o `kumi-core/go/errs`. O `apierr` não define código: só usa os `errs.Definition` que o `kumi-core` e o serviço definem, e o corpo de erro é o `errs.Problem`.

Serve todos os serviços da Kumi que publicam API HTTP.

## Objetivo

Cada serviço serve o próprio OpenAPI, gerado do código, e responde erro no mesmo formato problem+json com o catálogo do `kumi-core`.

# apidocs

### O que serve

Montado em `/v1/docs`, atende só `GET` e `HEAD`:

| Caminho | Conteúdo |
|---|---|
| `/v1/docs` | `301` para `docs/`, com `Location` relativo |
| `/v1/docs/` | a página do Swagger UI |
| `/v1/docs/openapi.json`, `/v1/docs/openapi.yaml` | o contrato. O formato de entrada sai byte a byte; o outro é convertido |
| `/v1/docs/swagger-ui-bundle.js`, `swagger-ui.css`, `swagger-initializer.js`, `favicon-32x32.png` | os assets |

- **URLs relativas:** os links da página e o redirect são relativos. Por isso a mesma rota funciona atrás da borda, que serve o Kura em `/kura` e tira o prefixo: o cliente abre `/kura/v1/docs` e o serviço vê `/v1/docs`.
- **Cabeçalhos:** `Content-Security-Policy` com `default-src 'none'`, `script-src 'self'` e `connect-src 'self'`, sem script inline. Também `X-Frame-Options: DENY`, `nosniff`, `Referrer-Policy: no-referrer`, `ETag` e `Cache-Control: no-cache`.
- **Sem requisição externa:** o selo do validador externo (`validator.swagger.io`) vem desligado.
- **"Try it out":** desligado por padrão. A página só lê o contrato.

### Uso

O documento vem do binário, não de arquivo lido do disco. Nos serviços code-first com huma, é o YAML que a própria API gera (`api.OpenAPI().YAML()`), a mesma função que o subcomando `openapi` usa no CI e que o `kumi-auth` lê para montar a `RoutePolicy`. Exemplo completo em `kumi-blocks/tools/examples/service-go`.

```go
spec, err := httpapi.ExportSpec()
if err != nil {
	return err
}
docs, err := apidocs.NewHandler(spec, apidocs.WithTitle("Kura Ledger API"))
if err != nil {
	return err
}
if err := apidocs.Mount(mux, "/v1/docs", docs); err != nil {
	return err
}
```

| Opção | Efeito |
|---|---|
| `WithTitle(t)` | título da página (padrão `API reference`) |
| `WithTryItOut(true)` | deixa a página enviar requisições (CSP `connect-src 'self'`: só para a mesma origem) |
| `WithServers("/kura")` | troca os `servers` do documento servido, para o "Try it out" passar pela borda |

### Ligar no Kura (não feito aqui)

1. No `httpkit.NewRouter`, antes do `mux.Handle("/v1/", ...)`, monte o handler. O padrão `GET /v1/docs/` é mais específico que `/v1/`, então ganha.
2. **Público** (SaaS e BYOC padrão): monte sem `authenticate`. A página só mostra o contrato, que já é público no portal.
3. **Protegido:** envolva o handler com um middleware que só chama `Verifier.VerifyAuthorization` (o `requireToken` do exemplo). As rotas de docs não estão no spec, então a `RoutePolicy` do `kumi-auth` responderia 403 a elas. Um navegador não manda bearer sozinho, então esse modo serve para quem chama com token (CLI, curl, outro serviço). Para pessoas, o caminho é o portal.
4. **Desligado:** não monte. Uma variável `API_DOCS_MODE=public|protected|off` no config do serviço escolhe entre os três (padrão `public`).

### Atualizar o Swagger UI

`make update-swagger-ui` baixa o `swagger-ui-dist` da versão fixada no script, confere o `sha512` (o `integrity` do registro npm) e copia só os arquivos usados. Para trocar a versão, rode `npm view swagger-ui-dist@<versão> dist.integrity` e atualize `VERSION` e `INTEGRITY` no script. Licença: Apache-2.0 (`go/apidocs/swaggerui/LICENSE` e `NOTICE`).

# apierr

### Uso

```go
api := humago.New(mux, config)
apierr.Install(api, errcodes.ListCatalog())

huma.Register(api, apierr.Declare(huma.Operation{
	OperationID: "createTransfer",
	Method:      http.MethodPost,
	Path:        "/v1/transfers",
	Security:    []map[string][]string{{"bearerAuth": {"kura:transfers:write"}}},
}, ledger.ErrInsufficientFunds, ledger.ErrAccountNotFound), createTransfer)
```

| Peça | Efeito |
|---|---|
| `Install(api, catalog, opts...)` | troca o `huma.NewError` por problem+json com `code`; registra o schema `Problem`; grava o catálogo em `x-kumi-errors`; documenta cada operação registrada depois dele |
| `Declare(op, defs...)` | os erros próprios da operação. Código fora do catálogo dá panic no registro |
| Cadeia comum | entra sozinha em toda rota (`DefaultChain()`): validação, 401, 403, 429, 500 e 503, todos do `kumi-core/errs`. `WithChain(defs...)` troca a lista |
| Por status | `allOf[Problem, {code: enum}]`, um exemplo por código e `x-kumi-error-codes` na operação; a resposta `default` do huma sai |
| Erro sem código | o status vira o código genérico (400/422 → `KUMI-0001`, 404 → `KUMI-0005` etc.); 5xx não leva `detail`; erros de validação viram `errors[]` com `KUMI-0010` |

### Teste de contrato

- `NewRecorder()` e `Recorder.Wrap(handler)` nos testes de integração registram o código de cada resposta problem+json por padrão de rota (`r.Pattern`).
- `Recorder.FindUndeclared(spec)` lista `"MÉTODO /path: código"` respondidos e não declarados.
- `FindUndocumented(spec, catalog...)` lista códigos do catálogo que nenhuma rota declara.

Exemplo completo em `kumi-blocks/tools/examples/service-go/internal/httpapi/contract_test.go`.

### Pendência

`KUMI-0016` (`usage_limit_reached`) e `KUMI-0017` (`license_expired`) ainda não estão no `kumi-core` do `develop`: estão no trabalho do `kumi-ratelimit` e do `kumi-license`. Quando entrarem no `errs`, acrescente as duas definições ao `DefaultChain()`. Até lá, um serviço que já os responda passa `WithChain(append(apierr.DefaultChain(), ...)...)`.

# Desenvolvimento

`make test`, `make lint`, `make update-swagger-ui`. O `go.mod` usa `replace` para o `kumi-core` local até ele ter versão publicada com o catálogo atual.

O módulo é `github.com/kumi-blocks/libs/kumi-openapi/go`. Um serviço o usa por `replace` para um checkout do `libs` ao lado dele, e os módulos irmãos deste repositório se acham do mesmo jeito. O [README da raiz](../README.md) explica os módulos e as versões.

## ADRs

- [10: Documentação de API](https://github.com/kumi-blocks/architecture/blob/develop/adr/10-documentacao-de-api.md)
- [12: Nagare, piloto da API gerada do código, com rate limit e licença](https://github.com/kumi-blocks/architecture/blob/develop/adr/12-nagare-piloto-api-gerada-rate-limit-licenca.md)
- [20: Kura, API gerada do código, com rate limit e licença](https://github.com/kumi-blocks/architecture/blob/develop/adr/20-kura-api-gerada-rate-limit-licenca.md)
