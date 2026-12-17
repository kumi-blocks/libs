# kumi-java-parent

Parent POM e BOM dos starters e serviços Java (ADR-0001, ADR-0011): Java 25, Spring Boot 4.1.3, Lombok, `spring-boot-starter-test` e JaCoCo com mínimo de 80% de linhas por módulo (o código gerado em `tech/kumi/contracts` fica fora da conta).

O Spotless com palantir-java-format roda o `check` na fase `validate`, então código sem formatar quebra o build. `make java-format` (aqui só instala o parent; na raiz formata todos os módulos Java e os fontes do template) aplica o formato.

`make java-test` instala o parent no `~/.m2`. Os starters o referenciam por versão, sem caminho relativo.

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
