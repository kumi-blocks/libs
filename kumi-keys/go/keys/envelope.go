package keys

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	formatVersion = "kk1"
	dekSize       = 32
	aadPrefix     = "kumi-keys/v1|"
)

var (
	b64             = base64.RawURLEncoding
	providerPattern = regexp.MustCompile(`^[a-z][a-z0-9]{0,31}$`)
)

type EnvelopeCipher struct {
	primary   Backend
	keyRef    string
	backends  map[string]Backend
	cacheTTL  time.Duration
	now       func() time.Time
	random    io.Reader
	mu        sync.Mutex
	dekByHash map[[sha256.Size]byte]cachedDEK
}

type cachedDEK struct {
	key       []byte
	expiresAt time.Time
}

var _ Cipher = (*EnvelopeCipher)(nil)

func NewEnvelopeCipher(primary Backend, keyRef string, cacheTTL time.Duration, fallbacks ...Backend) (*EnvelopeCipher, error) {
	if primary == nil {
		return nil, Rejectf("no primary key provider")
	}
	backends := map[string]Backend{}
	for _, b := range append([]Backend{primary}, fallbacks...) {
		if !providerPattern.MatchString(b.Name()) {
			return nil, Rejectf("provider name %q is not lowercase alphanumeric", b.Name())
		}
		if _, dup := backends[b.Name()]; dup {
			return nil, Rejectf("provider %q configured twice", b.Name())
		}
		backends[b.Name()] = b
	}
	return &EnvelopeCipher{
		primary:   primary,
		keyRef:    keyRef,
		backends:  backends,
		cacheTTL:  cacheTTL,
		now:       time.Now,
		random:    rand.Reader,
		dekByHash: map[[sha256.Size]byte]cachedDEK{},
	}, nil
}

func (c *EnvelopeCipher) Encrypt(ctx context.Context, cc CipherContext, plaintext []byte) (string, error) {
	if c.keyRef == "" {
		return "", Rejectf("KEYS_CIPHER_KEY is required to encrypt")
	}
	aad, err := buildContextAAD(cc)
	if err != nil {
		return "", err
	}
	dek, wrapped, err := c.primary.GenerateDataKey(ctx, c.keyRef, aad)
	if err != nil {
		return "", err
	}
	header := buildHeader(c.primary.Name(), c.keyRef, wrapped)
	aead, err := buildAEAD(dek)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize(), aead.NonceSize()+len(plaintext)+aead.Overhead())
	if _, err := io.ReadFull(c.random, nonce); err != nil {
		return "", Rejectf("read nonce: %v", err)
	}
	sealed := aead.Seal(nonce, nonce, plaintext, buildSealAAD(header, aad))
	return header + "." + b64.EncodeToString(sealed), nil
}

func (c *EnvelopeCipher) Decrypt(ctx context.Context, cc CipherContext, ciphertext string) ([]byte, error) {
	aad, err := buildContextAAD(cc)
	if err != nil {
		return nil, err
	}
	env, err := parseEnvelope(ciphertext)
	if err != nil {
		return nil, err
	}
	backend, ok := c.backends[env.provider]
	if !ok {
		return nil, Rejectf("ciphertext was sealed by provider %q, which is not configured", env.provider)
	}
	dek, err := c.unwrapDEK(ctx, backend, env, aad)
	if err != nil {
		return nil, err
	}
	aead, err := buildAEAD(dek)
	if err != nil {
		return nil, err
	}
	if len(env.sealed) < aead.NonceSize()+aead.Overhead() {
		return nil, invalidf("sealed payload is too short")
	}
	nonce, body := env.sealed[:aead.NonceSize()], env.sealed[aead.NonceSize():]
	plaintext, err := aead.Open(nil, nonce, body, buildSealAAD(env.header, aad))
	if err != nil {
		return nil, invalidf("ciphertext does not open with this context")
	}
	return plaintext, nil
}

func (c *EnvelopeCipher) NeedsRewrap(ciphertext string) bool {
	env, err := parseEnvelope(ciphertext)
	if err != nil {
		return true
	}
	if env.provider != c.primary.Name() || env.keyRef != c.keyRef {
		return true
	}
	return !c.primary.IsCurrentDataKey(env.keyRef, env.wrapped)
}

func (c *EnvelopeCipher) unwrapDEK(ctx context.Context, backend Backend, env envelope, aad []byte) ([]byte, error) {
	cacheKey := sha256.Sum256([]byte(env.header + "|" + string(aad)))
	now := c.now()
	if c.cacheTTL > 0 {
		c.mu.Lock()
		hit, ok := c.dekByHash[cacheKey]
		c.mu.Unlock()
		if ok && now.Before(hit.expiresAt) {
			return hit.key, nil
		}
	}
	dek, err := backend.UnwrapDataKey(ctx, env.keyRef, env.wrapped, aad)
	if err != nil {
		return nil, err
	}
	if c.cacheTTL > 0 {
		c.mu.Lock()
		c.evictExpired(now)
		c.dekByHash[cacheKey] = cachedDEK{key: dek, expiresAt: now.Add(c.cacheTTL)}
		c.mu.Unlock()
	}
	return dek, nil
}

func (c *EnvelopeCipher) evictExpired(now time.Time) {
	for k, v := range c.dekByHash {
		if !now.Before(v.expiresAt) {
			delete(c.dekByHash, k)
		}
	}
}

type envelope struct {
	header   string
	provider string
	keyRef   string
	wrapped  []byte
	sealed   []byte
}

func parseEnvelope(ciphertext string) (envelope, error) {
	parts := strings.Split(ciphertext, ".")
	if len(parts) != 5 || parts[0] != formatVersion {
		return envelope{}, invalidf("not a %s ciphertext", formatVersion)
	}
	if !providerPattern.MatchString(parts[1]) {
		return envelope{}, invalidf("bad provider field")
	}
	keyRef, err1 := b64.DecodeString(parts[2])
	wrapped, err2 := b64.DecodeString(parts[3])
	sealed, err3 := b64.DecodeString(parts[4])
	if err1 != nil || err2 != nil || err3 != nil || len(keyRef) == 0 || len(wrapped) == 0 {
		return envelope{}, invalidf("bad base64url field")
	}
	return envelope{
		header:   strings.Join(parts[:4], "."),
		provider: parts[1],
		keyRef:   string(keyRef),
		wrapped:  wrapped,
		sealed:   sealed,
	}, nil
}

func buildHeader(provider, keyRef string, wrapped []byte) string {
	return strings.Join([]string{formatVersion, provider, b64.EncodeToString([]byte(keyRef)), b64.EncodeToString(wrapped)}, ".")
}

func buildContextAAD(cc CipherContext) ([]byte, error) {
	if cc.Purpose == "" || cc.TenantID == "" {
		return nil, Rejectf("cipher context needs a purpose and a tenant")
	}
	if strings.Contains(cc.Purpose, "|") {
		return nil, Rejectf("cipher purpose must not contain '|'")
	}
	return []byte(aadPrefix + cc.Purpose + "|" + cc.TenantID), nil
}

func buildSealAAD(header string, contextAAD []byte) []byte {
	return append([]byte(header+"|"), contextAAD...)
}

func buildAEAD(dek []byte) (cipher.AEAD, error) {
	if len(dek) != dekSize {
		return nil, Rejectf("data key has %d bytes, want %d", len(dek), dekSize)
	}
	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, Rejectf("build cipher: %v", err)
	}
	return cipher.NewGCM(block)
}
