package keystest

import (
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"sync"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
)

const (
	ProviderName = "fake"
	dekSize      = 32
	versionSize  = 4
)

type Fake struct {
	mu          sync.Mutex
	now         func() time.Time
	unavailable bool
	rings       map[string]*fakeRing
	masters     map[string][][]byte
}

type fakeRing struct {
	alg      keys.Algorithm
	versions []fakeVersion
}

type fakeVersion struct {
	version keys.SigningKeyVersion
	private crypto.Signer
}

var _ keys.Backend = (*Fake)(nil)

func New() *Fake {
	return &Fake{now: time.Now, rings: map[string]*fakeRing{}, masters: map[string][][]byte{}}
}

func NewKeys(t testing.TB, cipherKey string) (*keys.Keys, *Fake) {
	t.Helper()
	fake := New()
	k, err := keys.New(fake, keys.Config{CipherKey: cipherKey, SigningAlgorithm: keys.ES256, DEKCacheTTL: keys.DefaultDEKCacheTTL})
	if err != nil {
		t.Fatal(err)
	}
	return k, fake
}

func (f *Fake) SetNow(now func() time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = now
}

func (f *Fake) SetUnavailable(unavailable bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unavailable = unavailable
}

func (f *Fake) RotateDataKey(keyRef string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.masters[keyRef] = append(f.masters[keyRef], randomBytes(dekSize))
}

func (f *Fake) Name() string { return ProviderName }

func (f *Fake) EnsureRing(_ context.Context, ring string, alg keys.Algorithm) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unavailable {
		return keys.Unavailablef("fake is down")
	}
	if r, ok := f.rings[ring]; ok {
		if r.alg != alg {
			return keys.Rejectf("ring %q holds %s keys, want %s", ring, r.alg, alg)
		}
		return nil
	}
	r := &fakeRing{alg: alg}
	if _, err := f.appendVersion(r); err != nil {
		return err
	}
	f.rings[ring] = r
	return nil
}

func (f *Fake) ListVersions(_ context.Context, ring string) ([]keys.SigningKeyVersion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, err := f.findRing(ring)
	if err != nil {
		return nil, err
	}
	out := make([]keys.SigningKeyVersion, 0, len(r.versions))
	for _, v := range r.versions {
		out = append(out, v.version)
	}
	return out, nil
}

func (f *Fake) Rotate(_ context.Context, ring string) (keys.SigningKeyVersion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, err := f.findRing(ring)
	if err != nil {
		return keys.SigningKeyVersion{}, err
	}
	return f.appendVersion(r)
}

func (f *Fake) Sign(_ context.Context, ring, kid string, signingInput []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, err := f.findRing(ring)
	if err != nil {
		return nil, err
	}
	for _, v := range r.versions {
		if v.version.KID != kid {
			continue
		}
		if priv, ok := v.private.(ed25519.PrivateKey); ok {
			return ed25519.Sign(priv, signingInput), nil
		}
		digest := sha256.Sum256(signingInput)
		rr, ss, err := ecdsa.Sign(rand.Reader, v.private.(*ecdsa.PrivateKey), digest[:])
		if err != nil {
			return nil, keys.Rejectf("sign: %v", err)
		}
		return keys.EncodeES256Signature(rr, ss)
	}
	return nil, keys.Rejectf("ring %q has no key %q", ring, kid)
}

func (f *Fake) GenerateDataKey(_ context.Context, keyRef string, aad []byte) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unavailable {
		return nil, nil, keys.Unavailablef("fake is down")
	}
	if len(f.masters[keyRef]) == 0 {
		f.masters[keyRef] = [][]byte{randomBytes(dekSize)}
	}
	version := len(f.masters[keyRef])
	dek := randomBytes(dekSize)
	aead := buildAEAD(f.masters[keyRef][version-1])
	nonce := randomBytes(aead.NonceSize())
	wrapped := binary.BigEndian.AppendUint32(nil, uint32(version))
	wrapped = append(wrapped, nonce...)
	wrapped = aead.Seal(wrapped, nonce, dek, aad)
	return dek, wrapped, nil
}

func (f *Fake) UnwrapDataKey(_ context.Context, keyRef string, wrapped, aad []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unavailable {
		return nil, keys.Unavailablef("fake is down")
	}
	if len(wrapped) < versionSize {
		return nil, keys.ErrInvalidCiphertext
	}
	version := int(binary.BigEndian.Uint32(wrapped))
	if version < 1 || version > len(f.masters[keyRef]) {
		return nil, keys.Rejectf("fake key %q has no version %d", keyRef, version)
	}
	aead := buildAEAD(f.masters[keyRef][version-1])
	body := wrapped[versionSize:]
	if len(body) < aead.NonceSize() {
		return nil, keys.ErrInvalidCiphertext
	}
	dek, err := aead.Open(nil, body[:aead.NonceSize()], body[aead.NonceSize():], aad)
	if err != nil {
		return nil, keys.ErrInvalidCiphertext
	}
	return dek, nil
}

func (f *Fake) IsCurrentDataKey(keyRef string, wrapped []byte) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(wrapped) >= versionSize && int(binary.BigEndian.Uint32(wrapped)) == len(f.masters[keyRef])
}

func (f *Fake) findRing(ring string) (*fakeRing, error) {
	if f.unavailable {
		return nil, keys.Unavailablef("fake is down")
	}
	r, ok := f.rings[ring]
	if !ok {
		return nil, keys.Rejectf("ring %q does not exist", ring)
	}
	return r, nil
}

func (f *Fake) appendVersion(r *fakeRing) (keys.SigningKeyVersion, error) {
	var private crypto.Signer
	if r.alg == keys.EdDSA {
		_, priv, _ := ed25519.GenerateKey(rand.Reader)
		private = priv
	} else {
		priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		private = priv
	}
	kid, err := keys.BuildKeyID(private.Public())
	if err != nil {
		return keys.SigningKeyVersion{}, err
	}
	v := keys.SigningKeyVersion{KID: kid, Algorithm: r.alg, PublicKey: private.Public(), CreatedAt: f.now().UTC()}
	r.versions = append(r.versions, fakeVersion{version: v, private: private})
	return v, nil
}

func buildAEAD(key []byte) cipher.AEAD {
	block, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(block)
	return aead
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}
