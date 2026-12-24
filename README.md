# Libs

As bibliotecas Go compartilhadas pelos serviços da Kumi. Cada pasta `kumi-*` é uma biblioteca com o próprio módulo Go, o próprio `Makefile` e o próprio README. Elas guardam as regras que todo serviço aplica do mesmo jeito: verificação do token, contexto de tenant, Postgres com RLS, eventos, erros, rate limit, licença, chaves e object storage.

## Objetivo

- Uma regra de borda ou de dados tem uma implementação só, usada por todos os serviços (ADR 02).
- Um serviço novo sobe com o mesmo bootstrap, os mesmos códigos de erro e a mesma forma de publicar eventos.
- As bibliotecas não conhecem nenhum serviço. Regra de um produto fica no repositório do produto.

## Bibliotecas

| Biblioteca | Para que serve | Quem usa |
|---|---|---|
| [`kumi-auth`](kumi-auth/README.md) | verifica o access token pelo JWKS, autoriza por escopo, DPoP e MFA nos escopos de dinheiro, quem chama cada rota e segundo fator nos escopos do contrato, chamada de um serviço a outro com a própria chave, rotação e revogação por evento, registro de acesso | kagi, mado, kanri, kura, nagare, kiroku |
| [`kumi-core`](kumi-core/README.md) | catálogo de erros `KUMI-*` e problem+json, ids UUIDv7, dinheiro, paginação por cursor, relógio | todos os serviços e `tools` |
| [`kumi-events`](kumi-events/README.md) | CloudEvents sobre Kafka ou Redpanda: relay do outbox, consumidor com inbox, DLQ, contrato AsyncAPI e remoção dos dados de um tenant encerrado | kagi, kanri, kura, nagare, kiroku |
| [`kumi-keys`](kumi-keys/README.md) | porta de chaves: assinatura e cifra por chave local, Vault Transit ou AWS KMS | kagi, mado, nagare, kiroku e `tools` |
| [`kumi-license`](kumi-license/README.md) | formato e verificação offline da licença assinada, e do `tenants.json` emitido com ela | kura, nagare, kanri e `tools` |
| [`kumi-openapi`](kumi-openapi/README.md) | serve o OpenAPI gerado do código com Swagger UI embutido e leva o catálogo de erros para o huma | todos os serviços |
| [`kumi-ratelimit`](kumi-ratelimit/README.md) | rate limit do plano por tenant e produto, em memória ou no Valkey | kura, nagare, kiroku |
| [`kumi-runtime`](kumi-runtime/README.md) | bootstrap do binário: config, `RUN_MODE`, health, shutdown, OpenTelemetry e o supervisor dos loops por tenant | todos os serviços |
| [`kumi-storage`](kumi-storage/README.md) | porta de object storage: S3, MinIO, Azure Blob, Google Cloud Storage e diretório local | kagi, kiroku |
| [`kumi-store`](kumi-store/README.md) | pool do Postgres, unidade de trabalho por tenant com RLS e outbox | todos os serviços |
| [`kumi-tenancy`](kumi-tenancy/README.md) | tenant no contexto a partir do `tid` verificado, e registro de tenants publicado pelo Kanri, com as extensões ligadas de cada um | todos os serviços e `tools` |
| [`kumi-testkit`](kumi-testkit/README.md) | contêineres, tenants, token local e asserts de CloudEvents para os testes de integração | os testes de todos os serviços |

## Módulos e versões

- O caminho de cada módulo é `github.com/kumi-blocks/libs/<biblioteca>/go`. Alguns adaptadores ficam num módulo à parte, para quem não usa aquele SDK não o carregar: `kumi-keys/go/awskms`, `kumi-storage/go/s3`, `kumi-storage/go/azblob` e `kumi-storage/go/gcs`. A CLI `kumi-events/cmd/kumi-events` e a suíte `kumi-auth/conformance` também são módulos próprios.
- Dentro deste repositório, um módulo acha o outro por `replace` para a pasta irmã. Não há `go.work`.
- As versões são publicadas por tag com o prefixo da pasta do módulo, como `kumi-core/go/v0.1.0`, por regra do Go para repositório com vários módulos. Os snapshots (`<módulo>/vX.Y.Z-snapshot.N`) saem da `develop`; a versão final sai só da `main`, pelo PR `Release X.Y.Z`.
- Quem usa uma biblioteca a pede pela versão publicada: `go get github.com/kumi-blocks/libs/kumi-core/go@kumi-core/go/v0.1.0-snapshot.1`. A tag fica num commit à parte, filho do commit da branch, em que cada módulo exige os irmãos na mesma versão.
- Entre dois snapshots, um commit da `develop` também serve: `go get github.com/kumi-blocks/libs/kumi-auth/go@<commit>` vira a pseudo-versão `v0.1.0-snapshot.1.0.<data>-<commit>`, acima do `snapshot.1` e abaixo do próximo. Para isso, o commit do `snapshot.1` faz parte da `develop`, e cada módulo exige os irmãos numa versão que existe.

## Rodar

As bibliotecas não têm binário próprio, exceto a CLI de eventos (`asyncapi`, `dlq` e `outbox requeue`). Sem argumentos, ela imprime o uso:

```bash
cd kumi-events/cmd/kumi-events && go run .
```

## Testar

Na raiz, cada alvo roda em toda biblioteca que o define:

```bash
make lint
make test
make test-integration
```

- `make test` roda os testes de unidade com `-race`.
- `make test-integration` precisa de Docker. Sobe Postgres, Redpanda, Valkey, Vault, local-kms e os emuladores de nuvem por Testcontainers ou `docker run`.
- `make lint` precisa do `golangci-lint`, com uma configuração só, `.golangci.yml` na raiz. O lint do `kumi-core` usa o `kumi-apitools` do repositório `tools`: a pasta irmã `../tools`, quando existe, ou um clone da tag fixada em `APITOOLS_VERSION`.

Para uma biblioteca só, rode os mesmos alvos dentro da pasta dela, como `make -C kumi-auth test`.

No CI, o workflow `ci` roda `make lint test` em pull request e em merge na `develop`. O workflow `integration` roda `make test-integration` e só começa à mão (`workflow_dispatch`).

Antes de todo push na `develop` que mude mais que Markdown, rode `make pre-push` com o Docker de pé, já com o `git pull --rebase` feito. Se a `develop` andar durante a rodada, faça o rebase e repita só quando os commits novos mexerem no código que a sua mudança usa ou altera. Ele roda o mesmo que o CI e mais as suítes que precisam de Docker (`make test-integration`). Essas o CI não roda, para poupar os minutos do Actions: o `integration.yml` só sobe à mão (`workflow_dispatch`). O `pre-push` também falha quando o código alcança uma vulnerabilidade publicada (`make vuln`, com o govulncheck em cada módulo) ou quando um commit novo traz um segredo (`make secrets`, com o gitleaks).

## ADRs

Os ADRs ficam no repositório [architecture](https://github.com/kumi-blocks/architecture/blob/develop/README.md). Cada biblioteca lista os seus no próprio README. Os que valem para o repositório inteiro:

- [02: Validação única, quem valida o quê no controle de acesso](https://github.com/kumi-blocks/architecture/blob/develop/adr/02-validacao-unica.md)
- [07: Isolamento dos dados por tenant](https://github.com/kumi-blocks/architecture/blob/develop/adr/07-dados-isolamento-por-tenant.md)
- [08: Eventos internos e streaming de eventos para o cliente](https://github.com/kumi-blocks/architecture/blob/develop/adr/08-eventos-e-streaming.md)
- [10: Documentação de API](https://github.com/kumi-blocks/architecture/blob/develop/adr/10-documentacao-de-api.md)
- [21: Fim do Hashira, tenants pelo Kanri e dados por RLS nos produtos](https://github.com/kumi-blocks/architecture/blob/develop/adr/21-fim-do-hashira-tenants-pelo-kanri-e-rls-nos-produtos.md)

Uma referência no formato `ADR-00NN` aponta para os ADRs anteriores ao reset, que ficam fora deste repositório como histórico.
