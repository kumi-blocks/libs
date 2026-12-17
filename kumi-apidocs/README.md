# kumi-apidocs

Serve o OpenAPI que o serviço carrega no binário e um Swagger UI para ele, na rota do próprio serviço (ADR `10-documentacao-de-api`). Tudo vem embutido no binário (`go:embed`): a página não carrega nada de CDN nem de outro host.

Pacote: `github.com/kumi-blocks/libs/kumi-apidocs/go/apidocs`. Única dependência: `go.yaml.in/yaml/v3`, a mesma do `kumi-auth`.

## O que serve

Montado em `/v1/docs`, atende só `GET` e `HEAD`:

| Caminho | Conteúdo |
|---|---|
| `/v1/docs` | `301` para `docs/`, com `Location` relativo |
| `/v1/docs/` | a página do Swagger UI |
| `/v1/docs/openapi.json`, `/v1/docs/openapi.yaml` | o contrato. O formato de entrada sai byte a byte; o outro é convertido |
| `/v1/docs/swagger-ui-bundle.js`, `swagger-ui.css`, `swagger-initializer.js`, `favicon-32x32.png` | os assets |

- **URLs relativas:** os links da página e o redirect são relativos. Por isso a mesma rota funciona atrás da borda, que serve o Kura em `/ledger` e tira o prefixo: o cliente abre `/ledger/v1/docs` e o serviço vê `/v1/docs`.
- **Cabeçalhos:** `Content-Security-Policy` com `default-src 'none'`, `script-src 'self'` e `connect-src 'self'`, sem script inline. Também `X-Frame-Options: DENY`, `nosniff`, `Referrer-Policy: no-referrer`, `ETag` e `Cache-Control: no-cache`.
- **Sem requisição externa:** o selo do validador externo (`validator.swagger.io`) vem desligado.
- **"Try it out":** desligado por padrão. A página só lê o contrato.

## Uso

O contrato vem do binário, não de arquivo lido do disco. No Go design-first, é o `GetContract()` que o `kumi-apitools` 0.2.0 gera ao lado do oapi-codegen: a cópia byte a byte do YAML commitado. Não use o `GetSpec()`/`GetSpecJSON()` do oapi-codegen: ele muda o documento (`operationId` com maiúscula, `required: false` removido).

```go
docs, err := apidocs.NewHandler(ledgerrest.GetContract(), apidocs.WithTitle("Kura Ledger API"))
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
| `WithServers("/ledger")` | troca os `servers` do documento servido, para o "Try it out" passar pela borda |

## Ligar no Kura (não feito aqui)

1. No `httpkit.NewRouter`, antes do `mux.Handle("/v1/", ...)`, monte o handler. O padrão `GET /v1/docs/` é mais específico que `/v1/`, então ganha.
2. **Público** (SaaS e BYOC padrão): monte sem `authenticate`. A página só mostra o contrato, que já é público no portal.
3. **Protegido:** `apidocs.Mount(mux, "/v1/docs", authenticate(docs))`. A `RoutePolicy` do `kumi-auth` responde 403 a padrão sem entrada, então `GET /v1/docs/` e `GET /v1/docs` entram em `authenticatedOnly`. Um navegador não manda bearer sozinho, então esse modo serve para quem chama com token (CLI, curl, outro serviço). Para pessoas, o caminho é o portal.
4. **Desligado:** não monte. Uma variável `API_DOCS_MODE=public|protected|off` no config do serviço escolhe entre os três (padrão `public`).

## Atualizar o Swagger UI

`make update-swagger-ui` baixa o `swagger-ui-dist` da versão fixada no script, confere o `sha512` (o `integrity` do registro npm) e copia só os arquivos usados. Para trocar a versão, rode `npm view swagger-ui-dist@<versão> dist.integrity` e atualize `VERSION` e `INTEGRITY` no script. Licença: Apache-2.0 (`go/apidocs/swaggerui/LICENSE` e `NOTICE`).

## Desenvolvimento

`make test`, `make lint`.
