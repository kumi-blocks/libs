# kumi-license

Licença da Kumi em todo cenário, inclusive no SaaS (ADR `04`, seção 6, e decisão 6 do `05`): um arquivo assinado pelo Kanri, verificado sem rede, com as chaves públicas embutidas no binário. Licença vencida recusa operações administrativas e upgrades com 403 `KUMI-0017`; o caminho do dinheiro nunca passa por ela.

Serve o Kura e o Nagare, que conferem a licença, o Kanri, que a registra, e a CLI de emissão do `tools`.

## Objetivo

Cada binário verifica a licença offline, com as chaves públicas embutidas, e, vencida, recusa operações administrativas e upgrades sem tocar no caminho do dinheiro.

## Pacotes

Pacotes: `github.com/kumi-blocks/libs/kumi-license/go/license` (formato, verificação, `Checker`) e `.../license/licensetest` (emissor de teste para os produtos). A ferramenta de emissão fica em `tools/kumi-license`.

## Arquivo

JWS compacto (`<cabeçalho>.<payload>.<assinatura>`), ES256 com assinatura `R||S`:

- cabeçalho: `{"alg": "ES256", "kid": "<thumbprint RFC 7638>", "typ": "kumi-license+jwt"}`. Outro `alg` ou `typ` (um access token, por exemplo) é recusado;
- payload: `license_id`, `customer`, `deployment_id` (só um rótulo, que ninguém confere), `products[]` (só o que se vende; extensão não entra), `registry_sha256`, `not_before`, `expires_at`, `warn_days` (padrão 30) e, só como informação, `contracted_volume`.
- `registry_sha256` é o SHA-256, em hexadecimal minúsculo, dos bytes do `tenants.json` emitido junto (`license.HashRegistry`). Presente no BYOC e no desenvolvimento por arquivo; ausente na licença do nosso SaaS (ADR 39).

A chave da licença é **outra**, não a de tokens. As chaves públicas confiáveis ficam em `go/license/trusted_keys.json`, embutido com `go:embed`: uma chave vinda do chart poderia ser trocada pelo cliente. O `kid` precisa ser o thumbprint da chave. Na rotação, a release aceita a chave antiga e a nova (as duas no arquivo). `Verify` devolve em `License.KeyID` a chave que assinou.

## Verificação

```go
cfg, err := config.Load[license.Config]()
cfg.Product = "kura" // vazio aceita qualquer licença, que sempre tem ao menos um produto
trusted, err := license.LoadTrustedKeys()
verifier, err := license.NewVerifier(trusted)
checker, err := license.NewChecker(cfg, verifier, logger)
err = checker.RequireRegistryMode(registryCfg.Feed == registry.FeedFile)
feed, err := registry.NewFeed(registryCfg, reg, brokers, logger, registry.WithFileVerifier(checker.VerifyRegistry))
registration, err := checker.RegisterMetrics()
app.AddWorker(app.NewPollingLoop("license", cfg.CheckEvery, logger, checker.Check))
mux.Handle("POST /kura/v1/ledgers", authenticate(checker.NewMiddleware()(createLedger)))
```

- **Na partida** (`NewChecker`): arquivo ausente, assinatura inválida, `kid` desconhecido, produto do serviço (`Config.Product`) fora de `products` ou `not_before` no futuro → erro, e o produto não sobe. Licença já vencida sobe: o caminho do dinheiro continua.
- **A cada `LICENSE_CHECK_EVERY`** (padrão `1h`, `Check`): relê o arquivo (o Secret montado se atualiza sem reinício). Arquivo novo válido substitui o anterior; arquivo inválido é logado em `ERROR` e o último válido continua valendo.
- **De onde vêm os tenants** (`RequireRegistryMode(file)`): licença com `registry_sha256` só serve com `TENANCY_FEED=file`, e licença sem ele é recusada com `file` (`ErrRegistryMode`). Sem isso, trocar o registro para um Kafka do próprio cliente pularia a conferência. Vale também para toda licença relida depois. O `migrate up` não chama: ele só usa a licença.
- **O par** (`VerifyRegistry(ctx, raw)`): compara o hash dos bytes exatos do `tenants.json` com a licença. Se não bate, relê a licença uma vez e compara de novo, o que cura a troca dos dois arquivos pela metade; se ainda não bate, devolve `ErrRegistryMismatch`. Na partida o produto não sobe; numa releitura o registro mantém o último arquivo bom e tenta outra vez na seguinte. `ReadStatus().RegistryMatches` diz se o último arquivo visto bate com a licença atual.
- **Estado** (`ReadStatus`): `active`; `expiring` a partir de `warn_days` antes de `expires_at` (log em `WARN`, sem ficar não pronto); `expired` a partir de `expires_at` (log em `ERROR`). Sem carência separada: o aviso faz esse papel.
- **Bloqueio**: `checker.NewMiddleware()` nas rotas administrativas (criação de ledger, app, webhook) e `checker.RequireActive(ctx)` na migração de upgrade devolvem `KUMI-0017 license_expired` (403) com a licença vencida. Nada é checado por requisição no caminho do dinheiro.
- **Métricas**: `kumi.license.days_remaining` (gauge OTel; `kumi_license_days_remaining` no Prometheus), negativa depois do vencimento, e `kumi.license.registry_mismatch`, 1 enquanto o `tenants.json` não é o da licença (só existe onde o registro vem de arquivo).
- Relógio do sistema, sem anti-adulteração (ADR `04`): quem garante é o contrato.

| Variável | Padrão | Uso |
|---|---|---|
| `LICENSE_FILE` | `/etc/kumi/license/license.jwt` | arquivo montado do Secret |
| `LICENSE_CHECK_EVERY` | `1h` | intervalo da releitura |
| `LICENSE_DEV_TRUSTED_KEYS_FILE` | — | só em binário compilado com `-tags kumi_dev`: chaves extras (mesmo formato do `trusted_keys.json`) para rodar o produto localmente com uma licença descartável. A imagem de release não tem a tag e ignora a variável (ADR 12) |

Testes de produto: `licensetest.NewIssuer(t)` gera uma chave em memória, emite licenças (`Issue`) e devolve o `Verifier` que confia nela (`BuildVerifier`).

## Emissão (uso interno)

A emissão fica fora da lib, em `tools/kumi-license` (ADR 22): a CLI assina o rascunho que o Kanri entrega (claims e `tenants.json` prontos), e o Kanri registra o token (ADR 39, seção 3). A chave privada nunca fica em arquivo aberto, repositório, variável de ambiente ou log: ela chega à CLI pela entrada padrão (cifrada em repouso com `age`) ou pela porta `kumi-keys` (Vault/OpenBao Transit). Quando houver OpenBao em produção, o Kanri assina com o mesmo `license.Issue` e o próprio adaptador `kumi-keys`.

`license.BuildTrustedKey` gera a entrada de `trusted_keys.json` a partir da chave pública.

## Rotação

`trusted_keys.json` aceita várias chaves. Uma chave nova entra numa release antes de assinar qualquer licença, e a antiga só sai depois que a última licença assinada com ela vencer ou for reemitida (ADR 22, seções 3 e 4).

## Pendente

`trusted_keys.json` tem uma chave. Falta a reserva (ADR 39, seção 3): o dono a gera, guarda a privada só offline e commita a entrada pública ao lado da atual (passo a passo em `tools/kumi-license/README.md`). Nada mais muda no código.

## Testar

Dentro desta pasta:

```bash
make test
make lint
```

O módulo é `github.com/kumi-blocks/libs/kumi-license/go`. Um serviço o usa por `replace` para um checkout do `libs` ao lado dele, e os módulos irmãos deste repositório se acham do mesmo jeito. O [README da raiz](../README.md) explica os módulos e as versões.

## ADRs

- [04: Planos, cotas, rate limit, medição de uso e licença](https://github.com/kumi-blocks/architecture/blob/develop/adr/04-planos-cotas-licenca.md)
- [05: Decisões aprovadas de borda e controle de acesso](https://github.com/kumi-blocks/architecture/blob/develop/adr/05-decisoes-aprovadas.md)
- [12: Nagare, piloto da API gerada do código, com rate limit e licença](https://github.com/kumi-blocks/architecture/blob/develop/adr/12-nagare-piloto-api-gerada-rate-limit-licenca.md)
- [22: Chave de assinatura da licença e pacote do BYOC](https://github.com/kumi-blocks/architecture/blob/develop/adr/22-chave-da-licenca-e-pacote-do-byoc.md)
- [39: Licença emitida, renovada e guardada pelo Kanri](https://github.com/kumi-blocks/architecture/blob/develop/adr/39-licenca-emitida-e-guardada-pelo-kanri.md)
