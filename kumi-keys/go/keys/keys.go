package keys

import (
	"context"
	"crypto"
	"time"
)

type Algorithm string

const (
	ES256 Algorithm = "ES256"
	EdDSA Algorithm = "EdDSA"
)

func ParseAlgorithm(s string) (Algorithm, error) {
	switch Algorithm(s) {
	case ES256, EdDSA:
		return Algorithm(s), nil
	default:
		return "", Rejectf("signing algorithm %q is not ES256 or EdDSA", s)
	}
}

type SigningKeyVersion struct {
	KID       string
	Algorithm Algorithm
	PublicKey crypto.PublicKey
	CreatedAt time.Time
}

type Signer interface {
	EnsureRing(ctx context.Context, ring string, alg Algorithm) error
	ListVersions(ctx context.Context, ring string) ([]SigningKeyVersion, error)
	Rotate(ctx context.Context, ring string) (SigningKeyVersion, error)
	Sign(ctx context.Context, ring, kid string, signingInput []byte) ([]byte, error)
}

type CipherContext struct {
	Purpose  string
	TenantID string
}

type Cipher interface {
	Encrypt(ctx context.Context, c CipherContext, plaintext []byte) (string, error)
	Decrypt(ctx context.Context, c CipherContext, ciphertext string) ([]byte, error)
	NeedsRewrap(ciphertext string) bool
}

type DataKeyProvider interface {
	GenerateDataKey(ctx context.Context, keyRef string, aad []byte) (plaintext, wrapped []byte, err error)
	UnwrapDataKey(ctx context.Context, keyRef string, wrapped, aad []byte) ([]byte, error)
	IsCurrentDataKey(keyRef string, wrapped []byte) bool
}

type Backend interface {
	Name() string
	Signer
	DataKeyProvider
}

type Factory interface {
	Name() string
	Open(ctx context.Context, cfg Config) (Backend, error)
}

type Keys struct {
	signer Signer
	cipher *EnvelopeCipher
}

func (k *Keys) Signer() Signer { return k.signer }

func (k *Keys) Cipher() Cipher { return k.cipher }

func New(primary Backend, cfg Config, fallbacks ...Backend) (*Keys, error) {
	cipher, err := NewEnvelopeCipher(primary, cfg.CipherKey, cfg.DEKCacheTTL, fallbacks...)
	if err != nil {
		return nil, err
	}
	return &Keys{signer: primary, cipher: cipher}, nil
}

func Open(ctx context.Context, cfg Config, factories ...Factory) (*Keys, error) {
	primary, err := openBackend(ctx, cfg, factories)
	if err != nil {
		return nil, err
	}
	var fallbacks []Backend
	if cfg.Fallback != nil {
		fallback, err := openBackend(ctx, *cfg.Fallback, factories)
		if err != nil {
			return nil, err
		}
		fallbacks = append(fallbacks, fallback)
	}
	return New(primary, cfg, fallbacks...)
}

func openBackend(ctx context.Context, cfg Config, factories []Factory) (Backend, error) {
	for _, f := range factories {
		if f.Name() == cfg.Provider {
			return f.Open(ctx, cfg)
		}
	}
	return nil, Rejectf("no factory for KEYS_PROVIDER %q", cfg.Provider)
}
