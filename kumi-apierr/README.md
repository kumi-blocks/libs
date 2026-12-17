# kumi-apierr

Liga o catálogo de erros do `kumi-core/go/errs` a uma API huma (ADR `10-documentacao-de-api`): toda resposta de erro sai em `application/problem+json` (RFC 9457) com `code`, e o OpenAPI gerado mostra, por rota e status, os códigos que ela pode responder.

## Uso

```go
api := humago.New(mux, config)
kumierr.Install(api, errcodes.ListCatalog())

huma.Register(api, kumierr.Declare(huma.Operation{
	OperationID: "createTransfer",
	Method:      http.MethodPost,
	Path:        "/v1/transfers",
	Security:    []map[string][]string{{"bearerAuth": {"ledger:transfers:write"}}},
}, ledger.ErrInsufficientFunds, ledger.ErrAccountNotFound), createTransfer)
```

| Peça | Efeito |
|---|---|
| `Install(api, catalog, opts...)` | troca o `huma.NewError` por problem+json com `code`; registra o schema `Problem`; grava o catálogo em `x-kumi-errors`; documenta cada operação registrada depois dele |
| `Declare(op, defs...)` | os erros próprios da operação. Código fora do catálogo dá panic no registro |
| Cadeia comum | entra sozinha em toda rota: validação, 401, 403, 429, 500, 503 e, quando existirem no `kumi-core`, `KUMI-0016` e `KUMI-0017`. `WithChain(defs...)` troca a lista |
| Por status | `allOf[Problem, {code: enum}]`, um exemplo por código e `x-kumi-error-codes` na operação; a resposta `default` do huma sai |
| Erro sem código | o status vira o código genérico (400/422 → `KUMI-0001`, 404 → `KUMI-0005` etc.); 5xx não leva `detail`; erros de validação viram `errors[]` com `KUMI-0010` |

## Teste de contrato

- `NewRecorder()` e `Recorder.Wrap(handler)` nos testes de integração registram o código de cada resposta problem+json por padrão de rota (`r.Pattern`).
- `Recorder.FindUndeclared(spec)` lista `"MÉTODO /path: código"` respondidos e não declarados.
- `FindUndocumented(spec, catalog...)` lista códigos do catálogo que nenhuma rota declara.

Exemplo completo em `kumi-blocks/tools/examples/service-go/internal/httpapi/contract_test.go`.

## Pendência

`KUMI-0016` (`usage_limit_reached`) e `KUMI-0017` (`license_expired`) ainda não estão no `kumi-core` do `develop`: estão no trabalho do `kumi-ratelimit` e do `kumi-license`. O `DefaultChain()` os inclui pelo `errs.Lookup` quando forem definidos, sem mudança aqui.

## Desenvolvimento

`make test`, `make lint`. O `go.mod` usa `replace` para o `kumi-core` local até ele ter versão publicada com o catálogo atual.
