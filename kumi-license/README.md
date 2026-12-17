# kumi-license

Licença da Kumi em todo cenário, inclusive no SaaS (ADR `04`, seção 6, e decisão 6 do `05`): um arquivo assinado pelo Kanri, verificado sem rede, com as chaves públicas embutidas no binário. Licença vencida recusa operações administrativas e upgrades com 403 `KUMI-0017`; o caminho do dinheiro nunca passa por ela.

Pacotes: `github.com/kumi-blocks/libs/kumi-license/go/license` (formato, verificação, `Checker`) e `.../license/licensetest` (emissor de teste para os produtos). A ferramenta de emissão é um módulo à parte, `cmd/kumi-license`, para o binário do produto não carregar o SDK da AWS nem código de assinatura.

## Arquivo

JWS compacto (`<cabeçalho>.<payload>.<assinatura>`), ES256 com assinatura `R||S`:

- cabeçalho: `{"alg": "ES256", "kid": "<thumbprint RFC 7638>", "typ": "kumi-license+jwt"}`. Outro `alg` ou `typ` (um access token, por exemplo) é recusado;
- payload: `license_id`, `customer`, `deployment_id`, `products[]`, `plugins[]`, `not_before`, `expires_at`, `warn_days` (padrão 30) e, só como informação, `contracted_volume`.

A chave da licença é **outra**, não a de tokens. As chaves públicas confiáveis ficam em `go/license/trusted_keys.json`, embutido com `go:embed`: uma chave vinda do chart poderia ser trocada pelo cliente. O `kid` precisa ser o thumbprint da chave. Na rotação, a release aceita a chave antiga e a nova (as duas no arquivo).

## Verificação

```go
cfg, err := config.Load[license.Config]()
trusted, err := license.LoadTrustedKeys()
verifier, err := license.NewVerifier(trusted)
checker, err := license.NewChecker(cfg, verifier, logger)
registration, err := checker.RegisterMetrics()
app.AddWorker(app.NewPollingLoop("license", cfg.CheckEvery, logger, checker.Check))
mux.Handle("POST /kura/v1/ledgers", authenticate(checker.NewMiddleware()(createLedger)))
```

- **Na partida** (`NewChecker`): arquivo ausente, assinatura inválida, `kid` desconhecido, produto (`LICENSE_PRODUCT`) fora de `products`, `deployment_id` diferente de `LICENSE_DEPLOYMENT_ID` (se configurado) ou `not_before` no futuro → erro, e o produto não sobe. Licença já vencida sobe: o caminho do dinheiro continua.
- **A cada `LICENSE_CHECK_EVERY`** (padrão `1h`, `Check`): relê o arquivo (o Secret montado se atualiza sem reinício). Arquivo novo válido substitui o anterior; arquivo inválido é logado em `ERROR` e o último válido continua valendo.
- **Estado** (`ReadStatus`): `active`; `expiring` a partir de `warn_days` antes de `expires_at` (log em `WARN`, sem ficar não pronto); `expired` a partir de `expires_at` (log em `ERROR`). Sem carência separada: o aviso faz esse papel.
- **Bloqueio**: `checker.NewMiddleware()` nas rotas administrativas (criação de ledger, app, webhook) e `checker.RequireActive(ctx)` na migração de upgrade devolvem `KUMI-0017 license_expired` (403) com a licença vencida. Nada é checado por requisição no caminho do dinheiro.
- **Métrica**: `kumi.license.days_remaining` (gauge OTel; `kumi_license_days_remaining` no Prometheus), negativa depois do vencimento.
- Relógio do sistema, sem anti-adulteração (ADR `04`): quem garante é o contrato.

| Variável | Padrão | Uso |
|---|---|---|
| `LICENSE_FILE` | `/etc/kumi/license/license.jwt` | arquivo montado do Secret |
| `LICENSE_PRODUCT` | — | obrigatória; precisa estar em `products` |
| `LICENSE_DEPLOYMENT_ID` | — | se definida, precisa ser igual ao `deployment_id` |
| `LICENSE_CHECK_EVERY` | `1h` | intervalo da releitura |
| `LICENSE_DEV_TRUSTED_KEYS_FILE` | — | só em binário compilado com `-tags kumi_dev`: chaves extras (mesmo formato do `trusted_keys.json`) para rodar o produto localmente antes de a chave do Kanri existir. A imagem de release não tem a tag e ignora a variável (ADR 12) |

Testes de produto: `licensetest.NewIssuer(t)` gera uma chave em memória, emite licenças (`Issue`) e devolve o `Verifier` que confia nela (`BuildVerifier`).

## Emissão (uso interno)

```bash
cd cmd/kumi-license && go build -o ../../.bin/kumi-license .
```

A chave privada nunca fica em arquivo do repositório. Ela vem de uma destas fontes:

- `LICENSE_SIGNING_KEY`: PEM de uma chave EC P-256 (PKCS#8 ou SEC 1) na variável de ambiente;
- a porta `kumi-keys`: `KEYS_PROVIDER` (`local`, `vault` ou `aws`) e as variáveis do provedor, com o anel `LICENSE_SIGNING_RING` (padrão `kumi-license`). Assina com a versão mais nova do anel. É o caminho do Kanri, com provedor não exportável.

```bash
kumi-license public-key -ensure-ring
```

Imprime a entrada `{"kid", "kty", "crv", "x", "y"}` da chave pública, para acrescentar em `go/license/trusted_keys.json` numa release. `-ensure-ring` cria o anel no provedor se não existir.

```bash
kumi-license issue -customer acme -deployment-id acme-prod -products kura,nagare -expires-at 2027-12-31T00:00:00Z -out license.jwt
```

`-license-id` (padrão: UUIDv7 novo), `-not-before` (padrão: agora), `-warn-days` (padrão 30) e `-plugins` são opcionais.

```bash
kumi-license verify -file license.jwt
```

Verifica com as chaves embutidas (ou `-trusted-keys <arquivo>`) e imprime o conteúdo.

## Pendente

`trusted_keys.json` está vazio: até a primeira chave de licença ser gerada no KMS (`kumi-license public-key -ensure-ring` com o provedor do Kanri) e a entrada ser commitada, `NewVerifier(LoadEmbeddedKeys())` falha e nenhum produto deve ligar o `Checker`.
