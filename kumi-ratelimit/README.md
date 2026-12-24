# kumi-ratelimit

Rate limit do plano, aplicado no produto depois da verificação do token e do estado do tenant (ADRs `02` e `04` da arquitetura). Uma porta, `ratelimit.IRateLimiter`, com dois adaptadores escolhidos por configuração; o produto tem um caminho só.

Serve os produtos com rate limit de plano: Kura, Nagare e Kiroku.

## Objetivo

O limite do plano vale por tenant e por produto, igual entre réplicas, e uma falha do Valkey nunca derruba uma requisição.

## Pacote

Pacote: `github.com/kumi-blocks/libs/kumi-ratelimit/go/ratelimit`.

## Balde

- Chave `tid:produto` (`Key{TenantID, Product}`), com o `tid` do token assinado, lido do tenant que o `kumi-tenancy` pôs no contexto. Pedir um token novo não zera o balde, e ninguém esvazia o balde de outro tenant mandando um `tid` falso.
- Com `WithServiceBuckets`, um serviço da Kumi que chama por um tenant tem um balde só dele, `tid:produto:service:<nome>`, com um múltiplo da taxa do tenant. Os apps do cliente não gastam o que o serviço precisa, nem o contrário (ADR 43, seção 5).
- Algoritmo GCRA: `RequestsPerSecond` sustentado, `Burst` de uma vez (nunca menor que a taxa). Uma requisição recusada não consome o balde.
- `Policy{}` (taxa 0) não limita.

## Adaptadores

| `RATELIMIT_BACKEND` | Tipo | Exatidão | Uso |
|---|---|---|---|
| `memory` (padrão) | `MemoryLimiter` | por réplica: o limite real é `limite × réplicas` | uma réplica, dev, BYOC com proteção grosseira |
| `valkey` | `ValkeyLimiter` + `DenialWindow` | exato entre réplicas: um balde no Valkey, com o relógio do Valkey | SaaS e qualquer instalação que venda limite por plano |

- **Valkey:** um script Lua por requisição (`EVALSHA`), chave `kumi:ratelimit:{<tid>}:<produto>` (a chave entre chaves mantém o tenant num slot do cluster), expirando quando o balde enche de novo. Timeout por chamada `RATELIMIT_VALKEY_TIMEOUT` (padrão `50ms`). A conexão é aberta na primeira requisição e refeita no máximo uma vez por segundo: o Valkey fora do ar não impede o produto de subir.
- **Falha do Valkey: falha aberta** (ADR `04`). O middleware loga `rate limiter unavailable, request allowed` e deixa a requisição passar. O rate limit protege capacidade e justiça comercial, não segurança.
- **Janela de recusa:** depois de um 429, a réplica responde 429 da memória até o `Retry-After`, sem ir ao Valkey. Uma troca de plano ignora a janela.

## HTTP

```go
cfg, err := config.Load[ratelimit.Config]()
limiter, closeLimiter, err := ratelimit.NewLimiterFromConfig(cfg)
defer closeLimiter()
limit := ratelimit.NewMiddleware(limiter, cfg.Product, ratelimit.NewContractPolicy(cfg.DefaultPolicy()), logger)
authenticate := auth.NewMiddleware(verifier, policy, tenantResolver, logger, auth.WithRateLimit(limit))
```

O middleware entra na cadeia fixa da `kumi-auth` pelo `auth.WithRateLimit`, como passo 4: token, escopo, tenant, rate limit. `PolicyFunc` diz o plano de cada tenant. `NewContractPolicy` usa o `rate` do contrato, que o registro do tenant traz no `tenancy.Tenant` (nos cabeçalhos, o plano `contract`), e os `RATELIMIT_DEFAULT_*` quando o contrato não tem `rate`. A taxa é um número inteiro: uma fração sobe para o próximo, e o máximo é 1.000.000 por segundo. `NewStaticPolicy` usa um plano só para todos. Para dar ao serviço um balde próprio, com 3 vezes a taxa: `ratelimit.NewMiddleware(..., logger, ratelimit.WithServiceBuckets(auth.ReadCallingService, 3))`.

| Caso | Resposta |
|---|---|
| dentro do limite | segue, com `RateLimit-Policy: "<plano>";q=<rps>;w=1;burst=<burst>` e `RateLimit: "<plano>";r=<restantes>;t=<segundos para encher>` |
| acima do limite | 429 `KUMI-0012` (`application/problem+json`), os mesmos cabeçalhos e `Retry-After` em segundos |
| sem plano para o tenant, ou taxa 0 | segue, sem cabeçalhos |
| limitador indisponível | segue, sem cabeçalhos, com log em `WARN` |

## Configuração

| Variável | Padrão | Uso |
|---|---|---|
| `RATELIMIT_BACKEND` | `memory` | `memory` ou `valkey` |
| `RATELIMIT_PRODUCT` | — | obrigatória; segunda parte da chave (`ledger`, `nagare`) |
| `RATELIMIT_DEFAULT_PLAN` | `default` | nome do plano nos cabeçalhos |
| `RATELIMIT_DEFAULT_RPS` | `0` | taxa do plano padrão; 0 não limita |
| `RATELIMIT_DEFAULT_BURST` | `0` | rajada do plano padrão (no mínimo a taxa) |
| `RATELIMIT_MAX_ENTRIES` | `100000` | baldes em memória e entradas da janela de recusa |
| `RATELIMIT_VALKEY_ADDRS` | — | obrigatória com `valkey`; endereços separados por vírgula |
| `RATELIMIT_VALKEY_USERNAME` / `RATELIMIT_VALKEY_PASSWORD` | — | autenticação |
| `RATELIMIT_VALKEY_TLS` | `false` | TLS 1.2+ |
| `RATELIMIT_VALKEY_TIMEOUT` | `50ms` | timeout de cada chamada |

`make test-integration` sobe um Valkey (testcontainers) e confere o limite exato entre três réplicas, o `Retry-After`, a expiração da chave e a falha aberta.

## Testar

Dentro desta pasta:

```bash
make test
make lint
make test-integration   # Valkey por Testcontainers
```

O módulo é `github.com/kumi-blocks/libs/kumi-ratelimit/go`. Um serviço o usa por `replace` para um checkout do `libs` ao lado dele, e os módulos irmãos deste repositório se acham do mesmo jeito. O [README da raiz](../README.md) explica os módulos e as versões.

## ADRs

- [02: Validação única, quem valida o quê no controle de acesso](https://github.com/kumi-blocks/architecture/blob/develop/adr/02-validacao-unica.md)
- [04: Planos, cotas, rate limit, medição de uso e licença](https://github.com/kumi-blocks/architecture/blob/develop/adr/04-planos-cotas-licenca.md)
- [12: Nagare, piloto da API gerada do código, com rate limit e licença](https://github.com/kumi-blocks/architecture/blob/develop/adr/12-nagare-piloto-api-gerada-rate-limit-licenca.md)
- [20: Kura, API gerada do código, com rate limit e licença](https://github.com/kumi-blocks/architecture/blob/develop/adr/20-kura-api-gerada-rate-limit-licenca.md)
