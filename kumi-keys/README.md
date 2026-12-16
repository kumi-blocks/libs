# kumi-keys

Porta de chaves da Kumi (ADR-0032): assinatura de tokens e cifra de segredos sem falar com a API de um provedor fora de um adaptador. Trocar o provedor (Vault Transit, chave local, AWS KMS) é configuração.

O módulo Go `github.com/kumi-labs/kumi-keys/go` usa só a biblioteca padrão e declara `go 1.26`. O adaptador da AWS ficará num módulo à parte (`.../go/awskms`), para quem não usa AWS não carregar o SDK.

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
- `Sign` devolve a assinatura no formato JWS: ES256 em `R||S` de 64 bytes, EdDSA em 64 bytes. ES256 é o padrão.
- `CipherContext{Purpose, TenantID}` amarra o texto cifrado ao uso e ao tenant. Os dois são obrigatórios.
- O texto cifrado é um envelope `kk1.<provedor>.<chave>.<dek embrulhada>.<nonce|cifrado>` (base64url), com AES-256-GCM e uma DEK nova por cifragem. As DEKs abertas ficam em cache por `KEYS_DEK_CACHE_TTL`.
- `NeedsRewrap` diz se o texto não está sob o provedor, a chave e a versão atuais. É o gancho do `rewrap` de cada serviço.

Erros: `keys.ErrUnavailable` (o provedor não respondeu; falhe a operação, sem fallback), `keys.ErrRejected` (o provedor ou a lib recusou) e `keys.ErrInvalidCiphertext`. Use `errors.Is`.

## Uso

```go
cfg, err := keys.ConfigFromEnv()
k, err := keys.Open(ctx, cfg, localkey.Factory{})
sig, err := k.Signer().Sign(ctx, cfg.SigningRing, kid, []byte(header+"."+payload))
ct, err := k.Cipher().Encrypt(ctx, keys.CipherContext{Purpose: "totp", TenantID: tid}, secret)
```

`keys.Open` recebe as fábricas dos provedores que o binário aceita, sem registro global. Em teste, `keystest.NewKeys(t, "chave")` devolve as portas sobre um fake em memória, que rotaciona, assina de verdade e simula queda (`SetUnavailable`).

## Configuração

| Variável | Descrição |
|---|---|
| `KEYS_PROVIDER` | `local` (e, nas próximas versões, `vault` e `awskms`). Obrigatória |
| `KEYS_CIPHER_KEY` | nome da chave de cifra do serviço (`kagi-totp`, `nagare-webhook-secrets`) |
| `KEYS_SIGNING_RING` | anel de assinatura (`kumi-token-signing`) |
| `KEYS_SIGNING_ALGORITHM` | `ES256` (padrão) ou `EdDSA` |
| `KEYS_DEK_CACHE_TTL` | cache das DEKs abertas, padrão `5m`; `0` desliga |
| `KEYS_LOCAL_DIR` | diretório da chave local |
| `KEYS_VAULT_ADDRESS`, `KEYS_VAULT_TOKEN`, `KEYS_VAULT_TRANSIT_MOUNT` | Vault Transit (o token só por variável de ambiente) |
| `KEYS_AWS_REGION`, `KEYS_AWS_ENDPOINT` | AWS KMS (o endpoint só para o emulador) |
| `KEYS_DECRYPT_FALLBACK_PROVIDER` e `KEYS_FALLBACK_*` | provedor antigo, só para decifrar durante uma migração |

## Chave local

`KEYS_LOCAL_DIR` é um diretório montado de um Secret. A lib só lê, nunca escreve, e relê a cada 30 s:

- cifra: `<chave>/v<n>`, cada arquivo com o base64 de 32 bytes aleatórios (`openssl rand -base64 32`). A versão mais alta cifra; todas decifram. A DEK é derivada por HKDF-SHA256 com sal aleatório e o contexto;
- assinatura: `<anel>/v<n>.pem`, uma chave PKCS#8 (`openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256`). O `CreatedAt` é a data de modificação do arquivo. `Rotate` não é suportado: quem opera põe o próximo `v<n>.pem`.

Sem backup desses arquivos, perder o Secret é perder o que foi cifrado (ADR-0032, item 9).

## Conformance

`conformance/cipher-vectors.json` traz textos cifrados pela chave local com chaves mestras fixas. Toda implementação (Go hoje, Java quando houver) precisa decifrá-los.

## Comandos

```bash
make test
make lint
```
