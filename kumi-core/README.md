# kumi-core

Base sem dependências pesadas (ADR-0003): `errs` (códigos `<PREFIXO>-<NNNN>` e problem+json), `ids` (UUIDv7 monotônico com relógio injetável), `money` (unidade mínima `int64` + asset, aritmética checada, `amount` em string no JSON), `page` (paginação por cursor) e `clock`.

`conformance/` tem os casos compartilhados com a implementação Java. Lib nova só entra com casos de conformidade.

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

## Java (`java/`)

`tech.kumi:kumi-core-spring-boot-starter`, Java 25 + Spring Boot 4 (ADR-0011). O `ErrorCode` (`tech.kumi.contracts.kumi.errors`) é gerado do mesmo `errors.yaml` pelo `errgen -java-out` no `generate-sources`, então Go e Java têm os mesmos códigos.

| Classe | Papel |
|---|---|
| `KumiException` + `ErrorDefinition` | erro com código, detalhe, campos (`withFields`) e headers (`withHeader`) |
| `ProblemExceptionHandler` | `@RestControllerAdvice`: `application/problem+json`; erro desconhecido vira `KUMI-0014` sem vazar a mensagem; validação vira `KUMI-0001` com campos `KUMI-0010` |
| `UuidV7Generator`, `UuidParser` | UUIDv7 monotônico com `Clock` injetável |
| `Money` | `int64` + asset, aritmética checada, `amount` em string no JSON (Jackson 3) |
| `CursorPagination` | `parseRequest`, `parseLimit`, `hashFilters`, `encodeCursor`/`decodeCursor`, `buildPage` |

Os testes rodam todos os arquivos de `conformance/` (`base_codes`, `errors`, `money`, `pagination`, `uuidv7`). `make java-test` roda `mvn install` com JaCoCo ≥ 80% de linhas.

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

O módulo é `github.com/kumi-blocks/libs/kumi-core/go`, versionado pelas tags `go/vX.Y.Z`.
