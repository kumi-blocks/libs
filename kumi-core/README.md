# kumi-core

Base sem dependências pesadas (ADR-0003): `errs` (códigos `<PREFIXO>-<NNNN>` e problem+json), `ids` (UUIDv7 monotônico com relógio injetável), `money` (unidade mínima `int64` + asset, aritmética checada, `amount` em string no JSON), `page` (paginação por cursor) e `clock`.

Serve todos os serviços da Kumi e o `tools`: é a base comum de erros, ids, dinheiro e paginação.

## Objetivo

Um código de erro, um formato de id e uma regra de dinheiro iguais em todo produto, sem dependência pesada.

## Conformidade

`conformance/` tem os casos como dados, independentes da linguagem. Lib nova só entra com casos de conformidade.

## Códigos KUMI-*

A fonte é `errors.yaml`, na raiz deste repo (ADR-0009). `go/errs/base.go` e `conformance/base_codes.yaml` são gerados a partir dele e não se editam à mão. Para incluir um código base: acrescente `{name, status, grpc, title}` no fim de `errors.yaml`, sem `code`, rode `make generate` (atribui o próximo `KUMI-NNNN`, escreve no yaml e gera os dois arquivos) e lance uma versão nova desta lib. Número lançado nunca muda. A conformidade falha se o `base.go` e o `base_codes.yaml` divergirem, e o `make lint` valida o catálogo.

O gerador e as regras vêm do `kumi-apitools` na versão fixada em `APITOOLS_VERSION` no `Makefile`.

## page

Paginação por cursor do ADR-0003, sem depender do transporte: o HTTP lê `limit`/`cursor`, o gRPC lê `page_size`/`page_token`, e os dois passam pelas mesmas regras.

```go
req, err := page.ParseQuery(r.URL.Query(), page.Filters{"ledger_id": ledgerID}) // ou page.ParseRequest(limitRaw, cursorRaw, filters)
rows, err := repo.List(ctx, filter, req)                                          // WHERE id < req.After.ID ORDER BY id DESC LIMIT req.FetchLimit()
p := page.Build(rows, req, func(a Account) page.Cursor { return page.Cursor{ID: a.ID} })
body := struct {
	Data []Account `json:"data"`
	Page page.Info `json:"page"`
}{p.Items, p.Info()}
```

- `limit`: padrão 50, de 1 a 200, só dígitos e sem zero à esquerda. Inválido gera `KUMI-0001` com `errors[]` `{field: limit, code: KUMI-0010}`.
- Cursor: base64url sem padding de `{"v":1,"k":<chave de ordenação>,"id":<uuid>,"f":<hash dos filtros>}`. Versão desconhecida, cursor malformado ou filtros diferentes dos que o geraram geram `KUMI-0011`.
- `Filters` entra no hash só com valores não vazios. O hash são os 8 primeiros bytes, em hex, do SHA-256 das chaves ordenadas, cada chave e valor escritos como `<tamanho em bytes>:<bytes>`.
- `Build` recebe até `limit + 1` linhas na ordem da página; a linha extra só indica `has_more`, e o `next_cursor` aponta para a última linha devolvida.
- O SQL de keyset fica no serviço. A ordem é estável por `(chave, id)`; o padrão é `id desc`, com `Cursor.Key` vazio.

## Testar

Dentro desta pasta:

```bash
make test
make lint       # inclui o api-lint do kumi-apitools sobre errors.yaml
make generate   # gera go/errs/base.go e conformance/base_codes.yaml
```

O `make lint` e o `make generate` usam o `kumi-apitools` da pasta irmã `../../tools/kumi-apitools` ou, sem ela, um clone da tag fixada em `APITOOLS_VERSION`.

O módulo é `github.com/kumi-blocks/libs/kumi-core/go`. Um serviço o usa por `replace` para um checkout do `libs` ao lado dele, e os módulos irmãos deste repositório se acham do mesmo jeito. O [README da raiz](../README.md) explica os módulos e as versões.

## ADRs

- [10: Documentação de API](https://github.com/kumi-blocks/architecture/blob/develop/adr/10-documentacao-de-api.md)
