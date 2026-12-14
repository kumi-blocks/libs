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
export GOPRIVATE='github.com/kumi-labs/*'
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

O módulo é `github.com/kumi-labs/kumi-runtime/go`, versionado pelas tags `go/vX.Y.Z`.
