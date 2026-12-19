# kumi-keys

Porta de chaves da Kumi (ADR-0032): assinatura de tokens e cifra de segredos sem falar com a API de um provedor fora de um adaptador. Trocar o provedor (Vault Transit, chave local, AWS KMS) é configuração.

Serve quem assina tokens ou cifra segredos: Kagi, Mado, Nagare, Kiroku e a CLI `kumi-license` do `tools`.

## Objetivo

Nenhum serviço fala com a API de um cofre fora de um adaptador, e trocar o provedor de chaves é só configuração.

## Módulos

O módulo Go `github.com/kumi-blocks/libs/kumi-keys/go` usa só a biblioteca padrão e declara `go 1.26`. O adaptador da AWS fica num módulo à parte (`github.com/kumi-blocks/libs/kumi-keys/go/awskms`, AWS SDK v2), para quem não usa AWS não carregar o SDK.

## Portas

```go
type Signer interface {
    EnsureRing(ctx context.Context, ring string, alg Algorithm) error
    ListVersions(ctx context.Context, ring string) ([]SigningKeyVersion, error)
    Rotate(ctx context.Context, ring string) (SigningKeyVersion, error)
    Sign(ctx context.Context, ring, kid string, signingInput []byte) ([]byte, error)
}

type Cipher interface {
    Encrypt(ctx context.Context, c CipherContext, plaintext []byte) (string, error)
    Decrypt(ctx context.Context, c CipherContext, ciphertext string) ([]byte, error)
    NeedsRewrap(ciphertext string) bool
}
```

- O `kid` é o thumbprint RFC 7638 da chave pública (`keys.BuildKeyID`). É opaco e igual em qualquer provedor.
- `Sign` devolve a assinatura no formato JWS: ES256 em `R||S` de 64 bytes. ES256 é o único algoritmo: o emissor e os produtos só aceitam ES256.
- `CipherContext{Purpose, TenantID}` amarra o texto cifrado ao uso e ao tenant. Os dois são obrigatórios.
- O texto cifrado é um envelope `kk1.<provedor>.<chave>.<dek embrulhada>.<nonce|cifrado>` (base64url), com AES-256-GCM e uma DEK nova por cifragem. As DEKs abertas ficam em cache por `KEYS_DEK_CACHE_TTL`.
- `NeedsRewrap` diz se o texto não está sob o provedor, a chave e a versão atuais. É o gancho do `rewrap` de cada serviço.

Erros: `keys.ErrUnavailable` (o provedor não respondeu; falhe a operação, sem fallback), `keys.ErrRejected` (o provedor ou a lib recusou) e `keys.ErrInvalidCiphertext`. Use `errors.Is`.

## Uso

```go
cfg, err := keys.ConfigFromEnv()
k, err := keys.Open(ctx, cfg, localkey.Factory{}, vaulttransit.Factory{})
sig, err := k.Signer().Sign(ctx, cfg.SigningRing, kid, []byte(header+"."+payload))
ct, err := k.Cipher().Encrypt(ctx, keys.CipherContext{Purpose: "totp", TenantID: tid}, secret)
```

`keys.Open` recebe as fábricas dos provedores que o binário aceita, sem registro global. Em teste, `keystest.NewKeys(t, "chave")` devolve as portas sobre um fake em memória, que rotaciona, assina de verdade e simula queda (`SetUnavailable`).

## Configuração

| Variável | Descrição |
|---|---|
| `KEYS_PROVIDER` | `local`, `vault` ou `aws` (este com `awskms.Factory{}`). Obrigatória |
| `KEYS_CIPHER_KEY` | nome da chave de cifra do serviço (`kagi-totp`, `nagare-webhook-secrets`) |
| `KEYS_SIGNING_RING` | anel de assinatura (`kumi-token-signing`) |
| `KEYS_SIGNING_ALGORITHM` | `ES256` (padrão e único aceito) |
| `KEYS_DEK_CACHE_TTL` | cache das DEKs abertas, padrão `5m`; `0` desliga |
| `KEYS_LOCAL_DIR` | diretório da chave local |
| `KEYS_VAULT_ADDRESS`, `KEYS_VAULT_TOKEN`, `KEYS_VAULT_TRANSIT_MOUNT` | Vault Transit (o token só por variável de ambiente) |
| `KEYS_AWS_REGION`, `KEYS_AWS_ENDPOINT` | AWS KMS (o endpoint só para o emulador). As credenciais vêm da cadeia padrão do SDK (IRSA, perfil da instância), nunca de arquivo da lib |
| `KEYS_DECRYPT_FALLBACK_PROVIDER` e `KEYS_FALLBACK_*` | provedor antigo, só para decifrar durante uma migração |

## Chave local

`KEYS_LOCAL_DIR` é um diretório montado de um Secret. A lib só lê, nunca escreve, e relê a cada 30 s:

- cifra: `<chave>/v<n>`, cada arquivo com o base64 de 32 bytes aleatórios (`openssl rand -base64 32`). A versão mais alta cifra; todas decifram. A DEK é derivada por HKDF-SHA256 com sal aleatório e o contexto;
- assinatura: `<anel>/v<n>.pem`, uma chave PKCS#8 (`openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256`). O `CreatedAt` é a data de modificação do arquivo. `Rotate` não é suportado: quem opera põe o próximo `v<n>.pem`.

Sem backup desses arquivos, perder o Secret é perder o que foi cifrado (ADR-0032, item 9).

## Vault Transit

O adaptador fala HTTP com a API do Transit, sem SDK. O token vem só de `KEYS_VAULT_TOKEN`.

- Cifra: a chave `KEYS_CIPHER_KEY` precisa existir como `aes256-gcm96` com `derived=true`. A DEK vem de `datakey/plaintext` com o contexto, e a DEK embrulhada é o `vault:v<n>:...` do Transit. Rotacionar a chave no Vault faz `NeedsRewrap` responder verdadeiro para os textos das versões antigas, que continuam decifrando.
- Assinatura: o anel é uma chave `ecdsa-p256` (ES256); outro tipo de chave é recusado. `EnsureRing` cria a chave se ela não existe, `Rotate` chama o `rotate` do Transit e `Sign` assina com a versão do `kid` (`key_version`). A assinatura ECDSA volta em DER e sai em `R||S`.
- Política mínima: `transit/datakey/plaintext/<chave>` e `transit/decrypt/<chave>` para quem cifra; `transit/keys/<anel>` (leitura), `transit/sign/<anel>` para quem assina; mais `transit/keys/<anel>` (escrita) e `transit/keys/<anel>/rotate` para quem rotaciona.
- Falha de rede, `429` e `5xx` viram `ErrUnavailable`; os demais `4xx` viram `ErrRejected`; um `400` ao abrir a DEK (contexto errado) vira `ErrInvalidCiphertext`.

## AWS KMS

Módulo `go/awskms`, que importa o `keys`. Uso: `keys.Open(ctx, cfg, awskms.Factory{})`.

- Cifra: `KEYS_CIPHER_KEY` é um nome (vira `alias/kumi/<nome>`), um alias, um key id ou um ARN de uma chave simétrica. A DEK vem de `GenerateDataKey` (`AES_256`) com o contexto em `EncryptionContext`, e a DEK embrulhada é o `CiphertextBlob`. A rotação automática do KMS troca o material por baixo da mesma chave e decifra os blobs antigos sozinha; por isso `NeedsRewrap` só responde verdadeiro quando o provedor ou a `KEYS_CIPHER_KEY` mudam.
- Assinatura: cada versão do anel é uma chave assimétrica com o alias `alias/kumi/<anel>/v<n>` (`ECC_NIST_P256`, ES256). `EnsureRing` cria a `v1` se não há nenhuma, `Rotate` cria a próxima chave e o alias, e `Sign` assina com a chave do `kid` (pelo digest SHA-256 e `ECDSA_SHA_256`, com DER convertido para `R||S`). O `CreatedAt` é a data do alias.
- Política mínima: `kms:GenerateDataKey` e `kms:Decrypt` na chave de cifra; `kms:ListAliases`, `kms:GetPublicKey` e `kms:Sign` nas chaves do anel; mais `kms:CreateKey` e `kms:CreateAlias` para quem rotaciona.
- `ThrottlingException`, `KMSInternalException`, `DependencyTimeoutException`, `KeyUnavailableException`, `LimitExceededException`, `5xx` e falha de rede viram `ErrUnavailable`; `InvalidCiphertextException` e `IncorrectKeyException` viram `ErrInvalidCiphertext`; o resto vira `ErrRejected`.
- Teste: os unitários usam um cliente KMS simulado em memória. O de integração usa o emulador `nsmithuk/local-kms` em container local, com credenciais falsas e sem conta AWS. Ele cobre a cifra e o anel ES256.

## Conformance

`conformance/cipher-vectors.json` traz textos cifrados pela chave local com chaves mestras fixas. Toda implementação precisa decifrá-los.

## Comandos

```bash
make test               # os dois módulos (go e go/awskms)
make lint
make test-integration   # sobe um Vault de dev e um local-kms descartáveis em containers locais e os derruba no fim
```

O módulo é `github.com/kumi-blocks/libs/kumi-keys/go`. Um serviço o usa por `replace` para um checkout do `libs` ao lado dele, e os módulos irmãos deste repositório se acham do mesmo jeito. O [README da raiz](../README.md) explica os módulos e as versões.

## ADRs

- [03: Segurança do token de acesso](https://github.com/kumi-blocks/architecture/blob/develop/adr/03-seguranca-do-token.md)
- [22: Chave de assinatura da licença e pacote do BYOC](https://github.com/kumi-blocks/architecture/blob/develop/adr/22-chave-da-licenca-e-pacote-do-byoc.md)
- [35: Segredos do ambiente](https://github.com/kumi-blocks/architecture/blob/develop/adr/35-segredos-do-ambiente.md)
