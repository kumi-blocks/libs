# kumi-storage

Porta de object storage da Kumi (ADR 33): os serviços gravam e leem arquivos sem falar com a API de uma nuvem fora de um adaptador. Trocar o provedor (AWS S3, MinIO, Azure Blob, Google Cloud Storage, diretório local) é configuração.

Serve os serviços que guardam arquivos: o Kiroku (arquivo da trilha) e o Kagi (logo do tenant).

## Objetivo

Nenhum serviço fala com a API de uma nuvem fora de um adaptador, e o mesmo código roda no SaaS e no BYOC de qualquer nuvem.

## Módulos

O módulo Go `github.com/kumi-blocks/libs/kumi-storage/go` usa só a biblioteca padrão e declara `go 1.26`. Cada SDK fica num módulo à parte, para quem não usa aquela nuvem não carregar o SDK:

| Módulo | Provedor | SDK |
|---|---|---|
| `.../kumi-storage/go` | pacote `storage` (porta, config, erros, escopo de tenant), `storagetest` (fake e conformidade), `localfs` | só a biblioteca padrão |
| `.../kumi-storage/go/s3` | AWS S3, MinIO, Ceph RGW | `minio-go` |
| `.../kumi-storage/go/azblob` | Azure Blob Storage | `azure-sdk-for-go` (`azblob`, `azidentity`) |
| `.../kumi-storage/go/gcs` | Google Cloud Storage | `cloud.google.com/go/storage` |

## Porta

```go
type Bucket interface {
    Put(ctx context.Context, key string, body io.Reader, opts PutOptions) (ObjectInfo, error)
    Open(ctx context.Context, key string, opts OpenOptions) (io.ReadCloser, ObjectInfo, error)
    Stat(ctx context.Context, key string) (ObjectInfo, error)
    Delete(ctx context.Context, key string) error
    List(ctx context.Context, prefix, cursor string, limit int) (ListPage, error)
    SignGetURL(ctx context.Context, key string, ttl time.Duration, opts SignOptions) (string, error)
    SignPutURL(ctx context.Context, key string, ttl time.Duration, opts SignOptions) (string, error)
    SetLegalHold(ctx context.Context, key string, on bool) error
    CheckBucket(ctx context.Context, req BucketRequirements) error
}
```

- `PutOptions`: `ContentType`, `Size` (`storage.UnknownSize` sobe em partes de 5 MiB sem saber o tamanho), `SHA256`, `Metadata`, `IfAbsent`, `Retention` e `LegalHold`.
- `SHA256` é conferido pela lib enquanto o corpo passa: se não bate, o upload falha com `ErrRejected` antes de o provedor gravar, e o digest fica no metadado `kumi-sha256`. `Open` sem faixa de um objeto com `kumi-sha256` confere o digest no fim da leitura. Sem `SHA256`, `Put` devolve o digest calculado em `ObjectInfo.SHA256`, mas não o grava.
- **Retenção só em modo compliance** (`Retention{Until}`): ninguém, nem o dono da conta, apaga antes do prazo. Governance não existe na porta.
- `IfAbsent` é a criação condicional (`If-None-Match: *` no S3 e no Azure, `ifGenerationMatch=0` no GCS); falha com `ErrExists`.
- `OpenOptions{Offset, Length}` lê uma faixa; `Length` zero lê até o fim. O `ObjectInfo` devolvido é o do objeto inteiro.
- `Delete` apaga todas as versões da chave, a corrente primeiro, e nunca deixa só um marcador. Chave ausente não é erro. Versão sob retenção ou legal hold responde `ErrLocked`.
- `List` é plano (sem delimitador), em ordem de chave, com até `limit` objetos (0 pede 1000, o máximo). O cursor é opaco; vazio quer dizer fim. O objeto listado traz só `Key`, `Size`, `ETag` e `ModifiedAt`.
- `CheckBucket(BucketRequirements{Lock, Encryption})` confere que o bucket existe, tem lock e cifra em repouso. Roda na subida e no `/readyz`.
- `SignGetURL` e `SignPutURL` aceitam TTL de até 7 dias. Nenhum uso da ADR 33 os chama: o navegador precisa alcançar o storage, o que no BYOC não é garantido.

Erros: `ErrNotFound`, `ErrExists`, `ErrLocked`, `ErrUnavailable` (rede, `429`, `5xx`: falhe sem fallback) e `ErrRejected`. Use `errors.Is`.

Toda chave, opção e digest passa pela mesma validação antes do backend: chave em UTF-8 de até 1024 bytes, sem `/` no início, sem segmento vazio, `.` ou `..`, sem caractere de controle; metadado com chave em minúsculas, dígitos e hífen, valor em ASCII imprimível, até 2 KiB no total; nome de bucket que S3, Azure e GCS aceitam.

## Uso

```go
cfg, err := storage.ConfigFromEnv()
client, err := storage.Open(ctx, cfg, s3.Factory{}, azblob.Factory{}, gcs.Factory{}, localfs.Factory{})
raw, err := client.OpenBucket(ctx, os.Getenv("KIROKU_ARCHIVE_BUCKET"))
err = raw.CheckBucket(ctx, storage.BucketRequirements{Lock: true, Encryption: true})
classed, err := storage.MarkClass(raw, "kiroku-archive")
archive, err := storage.ScopeToTenant(classed, tenantID)
info, err := archive.Put(ctx, "change/2026-11.ndjson.gz", body, storage.PutOptions{
    Size: size, SHA256: sum, IfAbsent: true, Retention: &storage.Retention{Until: until},
})
```

`storage.Open` recebe as fábricas dos provedores que o binário aceita, sem registro global. Um provedor por processo; um processo abre quantos buckets quiser.

## Tenants e buckets

- **Um bucket por uso** (classe de dado), porque lock, expiração e acesso são do bucket. O nome vem de `<SERVIÇO>_<USO>_BUCKET`.
- `storage.ScopeToTenant(bucket, tid)` devolve um `Bucket` que prefixa toda chave com `<tid>/`, limita o `List` ao prefixo, devolve as chaves sem ele e grava `kumi-tenant`. O serviço nunca monta o prefixo; o `Bucket` cru fica para jobs de manutenção.
- `storage.MarkClass(bucket, classe)` grava `kumi-class` em todo objeto.
- Ninguém cria bucket pelo código: a credencial do serviço só lê e grava objetos. No SaaS a infra cria; no BYOC, o cliente; no stack local, `mc mb --with-lock`.

## Configuração

O segredo só por variável de ambiente; a credencial da nuvem vem da cadeia padrão do SDK.

| Variável | Descrição |
|---|---|
| `STORAGE_PROVIDER` | `s3`, `azure`, `gcs` ou `local`, cada um com a sua fábrica. Obrigatória |
| `STORAGE_S3_ENDPOINT` | `host:porta` ou URL (o esquema decide `SECURE`); vazio é a AWS |
| `STORAGE_S3_REGION` | região |
| `STORAGE_S3_SECURE` | HTTPS, padrão `true` |
| `STORAGE_S3_PATH_STYLE` | `true` para MinIO e Ceph sem DNS por bucket; padrão `false` (automático) |
| `STORAGE_S3_ACCESS_KEY`, `STORAGE_S3_SECRET_KEY` | só MinIO e Ceph. Na AWS, a cadeia: ambiente, arquivo de credenciais, IRSA, papel da task ECS, perfil da instância |
| `STORAGE_S3_SSE` | `s3` ou `kms`: manda SSE em todo `Put`. Vazio usa a cifra padrão do bucket |
| `STORAGE_S3_KMS_KEY_ID` | chave do SSE-KMS, só com `STORAGE_S3_SSE=kms` |
| `STORAGE_AZURE_ACCOUNT_URL` | conta do Azure (`https://<conta>.blob.core.windows.net`); credencial por `DefaultAzureCredential` (workload identity) |
| `STORAGE_AZURE_ACCOUNT_KEY` | só o Azurite |
| `STORAGE_GCS_PROJECT` | projeto do GCS; credencial por ADC (workload identity) |
| `STORAGE_GCS_ENDPOINT` | só o emulador (`http://host:porta/storage/v1/`), que roda sem autenticação |
| `STORAGE_LOCAL_DIR` | diretório do `localfs` |
| `STORAGE_REQUIRE_ENCRYPTION` | padrão `true`. `false` desliga a conferência de cifra do `CheckBucket` (MinIO local sem KMS) |

## S3

Módulo `go/s3`, sobre `minio-go`: fala o S3 da AWS (com IRSA), o MinIO e o Ceph RGW.

- Bucket apto a arquivo: Object Lock ligado na criação (o que liga o versionamento). `CheckBucket` lê `GetObjectLockConfiguration` e, para cifra, `GetBucketEncryption`; um cliente com `STORAGE_S3_SSE` cumpre a cifra sem padrão no bucket.
- Retenção: `COMPLIANCE` com `RetainUntilDate`; legal hold: `ON/OFF` na versão corrente. Todo `PUT` manda `Content-MD5`, que a AWS exige com object lock.
- `Delete` apaga cada versão pelo `VersionID`. A AWS responde `AccessDenied` e o MinIO `InvalidRequest` a uma versão travada; a lib lê a retenção e o legal hold da versão para responder `ErrLocked` em vez de `ErrRejected`.
- Falha de rede, `SlowDown`, `429` e `5xx` viram `ErrUnavailable`; `NoSuchKey`, `NoSuchBucket` e `404` viram `ErrNotFound`; `412` vira `ErrExists`.
- Política mínima de IAM por bucket: `s3:PutObject`, `s3:GetObject`, `s3:DeleteObject`, `s3:DeleteObjectVersion`, `s3:ListBucket`, `s3:ListBucketVersions`, `s3:GetBucketObjectLockConfiguration`, `s3:GetEncryptionConfiguration`, `s3:PutObjectRetention`, `s3:GetObjectRetention`, `s3:PutObjectLegalHold` e `s3:GetObjectLegalHold`.

## Azure Blob

Módulo `go/azblob`. Um container é um bucket.

- Bucket apto a arquivo: conta com versionamento e container com imutabilidade por versão. `CheckBucket` lê `IsImmutableStorageWithVersioningEnabled` do container. O Azure cifra sempre em repouso; a CMK é configuração da conta, e `Encryption` sempre passa.
- O corpo vai em blocos de 4 MiB (um só `Put Blob` quando cabe num bloco), e a retenção (`ImmutabilityPolicyMode: Locked`), o legal hold, os metadados e o `If-None-Match: *` vão no mesmo `Put Blob` ou `Put Block List`: o blob nasce travado.
- Os nomes de metadado do Azure são identificadores C#: o adaptador troca `-` por `_` na ida e desfaz na volta.
- `Delete` apaga o blob base e depois cada versão. `BlobImmutableDueToPolicy`, ou um `409` sobre um blob com hold ou retenção vigente, vira `ErrLocked`.
- SAS: com a chave da conta (Azurite) ou com uma chave de delegação de usuário pedida pela identidade de workload. Um `PUT` assinado também manda `x-ms-blob-type: BlockBlob`.
- Papel mínimo: `Storage Blob Data Contributor` no container; a URL assinada pede também a ação `generateUserDelegationKey` na conta.

## Google Cloud Storage

Módulo `go/gcs`.

- Bucket apto a arquivo: object retention ligado (`objectRetention.mode = Enabled`), que `CheckBucket` lê. O GCS cifra sempre em repouso; a CMEK é do bucket, e `Encryption` sempre passa.
- Retenção do objeto em modo `Locked`; legal hold é o hold temporário. Os dois vão no mesmo upload. Até 8 MiB vai num pedido só; acima, upload resumível em pedaços de 8 MiB.
- `Delete` apaga a geração viva e, num bucket versionado, as gerações antigas. Um `403` sobre um objeto com hold ou retenção vigente vira `ErrLocked`.
- URL assinada V4: o cliente acha quem assina sozinho, a chave da conta de serviço do ADC ou o `signBlob` do IAM da conta de serviço da workload (`iam.serviceAccountTokenCreator`).
- Com `STORAGE_GCS_ENDPOINT` (emulador) o cliente roda sem autenticação e lê pela API JSON.
- Papel mínimo: `roles/storage.objectUser` no bucket e `storage.buckets.get` para o `CheckBucket`.

## localfs

Só para desenvolvimento e teste de unidade. Cada bucket é um diretório (`localfs.New(dir).CreateBucket(nome, lock)`), cada objeto um arquivo com um `.meta.json` ao lado. Num bucket criado com `lock` a retenção e o legal hold ficam guardados e o `Delete` os respeita, mas `CheckBucket` com `Lock` falha sempre: arquivo em disco não é WORM, e nenhum serviço arquiva nele. `CheckBucket` com `Encryption` também falha. Não serve URL assinada.

## Testes

- `storagetest.NewBucket(t, storagetest.BucketOptions{Lock: true})` devolve um bucket sobre um fake em memória com retenção, legal hold e queda simulada (`SetUnavailable`).
- `storagetest.Suite{OpenBucket: ..., Missing: ...}.Run(t)` é a conformidade que todo backend passa. O backend entrega um bucket de cada tipo (`Plain`, `Locked`, `Missing`, `Unreachable`) e declara em `Missing` as capacidades que o ambiente não tem (`lock`, `legal-hold`, `worm`, `signed-url`, `range`, `encryption`, `outage`), com o motivo; o caso que precisa delas pula com esse motivo. Cada caso grava sob um tenant próprio, e o caso de isolamento prova que um escopo não lê, lista nem apaga o outro.
- `kumi-testkit/go/miniotest` sobe o MinIO com uma chave de cifra estática (SSE-S3 sem KMS), cria buckets com e sem lock (`CreateBucket`) e preenche `STORAGE_*` (`Configure(t)`). `go/azblob/azuritetest` e `go/gcs/gcstest` fazem o mesmo para o Azurite e o fake-gcs-server; ficam aqui até um segundo usuário aparecer, pela regra do testkit.

| Backend | Ambiente | Casos pulados |
|---|---|---|
| fake em memória | `storagetest` | `signed-url` |
| `localfs` | diretório temporário | `worm`, `signed-url`, `encryption`, `outage` |
| `s3` | MinIO (`bitnamilegacy/minio:2025.7.23`) | nenhum |
| `azblob` | Azurite (`azurite:3.38.0`) | `worm` (não cria container com imutabilidade por versão), `lock` e `legal-hold` (aceita os headers e os ignora: o blob não trava nem os informa) |
| `gcs` | fake-gcs-server (`1.56.1`) | `worm` (descarta o `objectRetention` do bucket), `lock` (guarda e informa a retenção do objeto, mas apaga antes do prazo), `legal-hold` (descarta o `temporaryHold`), `signed-url` (não confere assinatura e recusa o `PUT` assinado; o cliente do emulador não tem chave para assinar) |

O WORM do Azure e do GCS e as URLs assinadas do GCS só são provados no job de nuvem real.

### Nuvem real

`make test-cloud` roda a conformidade inteira, lock incluído, contra uma conta de teste de cada nuvem cujas variáveis estiverem definidas; as outras pulam. Os buckets existem antes, criados pela infra:

| Nuvem | Variáveis | Credencial |
|---|---|---|
| AWS | `STORAGE_TEST_AWS_REGION`, `STORAGE_TEST_AWS_BUCKET` (com cifra padrão), `STORAGE_TEST_AWS_LOCKED_BUCKET` (com Object Lock) | cadeia da AWS (`AWS_PROFILE`, ambiente, IRSA) |
| Azure | `STORAGE_TEST_AZURE_ACCOUNT_URL` (conta com versionamento), `STORAGE_TEST_AZURE_CONTAINER`, `STORAGE_TEST_AZURE_LOCKED_CONTAINER` (com imutabilidade por versão) | `DefaultAzureCredential` (`az login`, workload identity) |
| GCS | `STORAGE_TEST_GCS_PROJECT`, `STORAGE_TEST_GCS_BUCKET`, `STORAGE_TEST_GCS_LOCKED_BUCKET` (com object retention) | ADC (`gcloud auth application-default login` não assina URL: use uma chave de conta de serviço em `GOOGLE_APPLICATION_CREDENTIALS` ou `iam.serviceAccountTokenCreator`) |

A retenção dos casos dura segundos; os objetos travados somem no fim do caso.

## Comandos

```bash
make test               # unitários dos quatro módulos, com o fake e o localfs passando a conformidade
make lint
make test-integration   # a conformidade em cada emulador, por Testcontainers
make test-cloud         # a conformidade nas contas de teste
```

O módulo é `github.com/kumi-blocks/libs/kumi-storage/go`. Um serviço o usa por `replace` para um checkout do `libs` ao lado dele, e os módulos irmãos deste repositório se acham do mesmo jeito. O [README da raiz](../README.md) explica os módulos e as versões.

## ADRs

- [33: `kumi-storage`, uma porta única de object storage](https://github.com/kumi-blocks/architecture/blob/develop/adr/33-kumi-storage-object-storage-unificado.md)
