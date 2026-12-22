# kumi-runtime

Bootstrap de todo binário Go: config por env, `RUN_MODE` (`api`, `worker`, `all`), `/healthz` e `/readyz` na porta admin, graceful shutdown com drain e OpenTelemetry (traces, métricas e logs via OTLP/HTTP, log JSON com `trace_id`).

Serve todos os binários Go da Kumi: é o bootstrap comum de cada serviço.

## Objetivo

Todo serviço sobe, se mostra pronto, encerra e exporta telemetria do mesmo jeito, com a mesma configuração por ambiente.

## Configuração

| Variável | Padrão |
|---|---|
| `RUN_MODE` | `all` |
| `HTTP_ADDR` / `ADMIN_ADDR` | `:8080` / `:8081` |
| `DEPLOYMENT_ENV` | `local` |
| `LOG_LEVEL` | `info` |
| `SHUTDOWN_TIMEOUT` / `SHUTDOWN_DRAIN_DELAY` | `25s` / `3s` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://localhost:4318` |
| `OTEL_SDK_DISABLED` | `false` |

## Perfis (`KUMI_ENV`)

`config.Load` (e `config.ApplyProfile`) aplica o perfil antes de ler as variáveis:

| `KUMI_ENV` | Onde o serviço roda | Arquivo |
|---|---|---|
| (vazio) | testes e compose: só variáveis de ambiente | nenhum |
| `local` | máquina de quem desenvolve, usando a infra do ambiente de dev | `config/local.env` |
| `dev` | cluster k3s do ambiente de dev | `config/dev.env` |
| `prod` | reservado | `config/prod.env` |

- O arquivo fica em `KUMI_CONFIG_DIR` (padrão `config`, relativo ao diretório de trabalho; na imagem, `/config`). Formato `CHAVE=valor`, `#` comenta, aspas opcionais.
- Variável de ambiente sempre vence o arquivo: o arquivo só define o que o processo ainda não tem. As variáveis entram no ambiente do processo, então o SDK do OpenTelemetry (`OTEL_*`) também as vê.
- Valores podem usar `${NOME}`. Referência a variável vazia ou ausente é erro (por exemplo `KUMI_DEV_HOST` no perfil `local`).
- No perfil `local`, `KUMI_DEV_USER` vem do usuário do sistema quando não definido, em minúsculas e só com `[a-z0-9_]`, para isolar banco e consumer groups de cada pessoa (`kura_${KUMI_DEV_USER}`).

## Traces de HTTP

`a.AddHTTPAPI` já abre o span de cada requisição e continua o trace de quem chama. Um serviço que atende num servidor que não é o do `App` (o Kagi) passa o handler por `a.InstrumentHTTP(handler)`.

Para a chamada que sai, `app.NewTracedTransport(base)` abre o span do cliente e manda o `traceparent`. O baggage não segue: é o que o chamador escreveu.

Nenhum dos dois guarda a query da URL no span.

## Testar

Dentro desta pasta:

```bash
make test
make lint
```

O módulo é `github.com/kumi-blocks/libs/kumi-runtime/go`. Um serviço o usa por `replace` para um checkout do `libs` ao lado dele, e os módulos irmãos deste repositório se acham do mesmo jeito. O [README da raiz](../README.md) explica os módulos e as versões.

## ADRs

- [37: Observabilidade do ambiente](https://github.com/kumi-blocks/architecture/blob/develop/adr/37-observabilidade-do-ambiente.md)
