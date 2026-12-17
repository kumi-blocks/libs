# kumi-runtime

Bootstrap de todo binário Go: config por env, `RUN_MODE` (`api`, `worker`, `all`), `/healthz` e `/readyz` na porta admin, graceful shutdown com drain e OpenTelemetry (traces, métricas e logs via OTLP/HTTP, log JSON com `trace_id`).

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

## Java (`java/`)

`tech.kumi:kumi-runtime-spring-boot-starter`. Lê as mesmas variáveis do Go e as traduz para o Spring num `EnvironmentPostProcessor`:

| Variável | Efeito |
|---|---|
| `RUN_MODE` (`api`, `worker`, `all`) | `worker` desliga o servidor web; `kumi.worker.enabled` e `kumi.api.enabled` ligam relay/consumidores e API |
| `HTTP_ADDR` (`:8080`) | `server.port` / `server.address` |
| `ADMIN_ADDR` (`:8081`) | servidor admin (JDK `HttpServer`) com `/healthz` e `/readyz`, também em modo `worker` |
| `SHUTDOWN_TIMEOUT` (`25s`), `SHUTDOWN_DRAIN_DELAY` (`3s`) | shutdown gracioso; no stop o `/readyz` responde `draining` e espera o drain antes de parar o servidor web |
| `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_SERVICE_NAME`, `OTEL_SDK_DISABLED` | traces OTLP/HTTP em `<endpoint>/v1/traces` |
| `LOG_LEVEL` | `logging.level.root` |
| `KAFKA_BROKERS` | `kumi.events.brokers` (relay e consumidores do `kumi-events`) |

Checagens de prontidão são beans `IReadinessCheck`.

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

O módulo é `github.com/kumi-blocks/libs/kumi-runtime/go`, versionado pelas tags `go/vX.Y.Z`.
