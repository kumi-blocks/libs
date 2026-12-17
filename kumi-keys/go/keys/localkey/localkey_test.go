package localkey

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
)

const ring = "kumi-token-signing"

var totpOne = keys.CipherContext{Purpose: "totp", TenantID: "01900000-0000-7000-8000-000000000001"}

func newBackend(t *testing.T, dir string) *Backend {
	t.Helper()
	b, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeMaster(t *testing.T, dir, name string, version int, master []byte) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "v"+strconv.Itoa(version)), []byte(base64.StdEncoding.EncodeToString(master)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeSigningKey(t *testing.T, dir string, version int, alg keys.Algorithm) crypto.PublicKey {
	t.Helper()
	var priv crypto.Signer
	if alg == "EdDSA" {
		_, priv, _ = ed25519.GenerateKey(rand.Reader)
	} else {
		priv, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ring)
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := os.WriteFile(filepath.Join(path, "v"+strconv.Itoa(version)+".pem"), pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return priv.Public()
}

func randomMaster() []byte {
	m := make([]byte, masterKeySize)
	_, _ = rand.Read(m)
	return m
}

func TestLocalCipherRoundTripAndRotation(t *testing.T) {
	dir := t.TempDir()
	writeMaster(t, dir, "kagi-totp", 1, randomMaster())
	b := newBackend(t, dir)
	now := time.Now()
	b.now = func() time.Time { return now }
	k, err := keys.New(b, keys.Config{CipherKey: "kagi-totp", DEKCacheTTL: 0})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	old, err := k.Cipher().Encrypt(ctx, totpOne, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}

	writeMaster(t, dir, "kagi-totp", 2, randomMaster())
	if k.Cipher().NeedsRewrap(old) {
		t.Fatal("v2 must not be seen before the refresh")
	}
	now = now.Add(DefaultRefresh)

	if !k.Cipher().NeedsRewrap(old) {
		t.Fatal("v1 ciphertext needs a rewrap once v2 exists")
	}
	got, err := k.Cipher().Decrypt(ctx, totpOne, old)
	if err != nil || string(got) != "secret" {
		t.Fatalf("v1 must still open: %q, %v", got, err)
	}
	fresh, err := k.Cipher().Encrypt(ctx, totpOne, []byte("secret"))
	if err != nil || k.Cipher().NeedsRewrap(fresh) {
		t.Fatalf("fresh ciphertext must be under v2: %v", err)
	}
}

func TestLocalCipherFailsWhenTheVersionIsGone(t *testing.T) {
	dir := t.TempDir()
	writeMaster(t, dir, "kagi-totp", 1, randomMaster())
	b := newBackend(t, dir)
	wrapped := make([]byte, versionSize+saltSize)
	wrapped[3] = 9

	if _, err := b.UnwrapDataKey(context.Background(), "kagi-totp", wrapped, nil); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
	if _, err := b.UnwrapDataKey(context.Background(), "kagi-totp", []byte{1}, nil); !errors.Is(err, keys.ErrInvalidCiphertext) {
		t.Fatalf("got %v", err)
	}
	if b.IsCurrentDataKey("kagi-totp", []byte{1}) || b.IsCurrentDataKey("missing", wrapped) {
		t.Fatal("bad wrapped data is never current")
	}
}

func TestLocalRefusesBadKeyMaterial(t *testing.T) {
	dir := t.TempDir()
	writeMaster(t, dir, "short", 1, []byte("too short"))
	if err := os.MkdirAll(filepath.Join(dir, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	b := newBackend(t, dir)

	for name, keyRef := range map[string]string{
		"short master": "short",
		"no versions":  "empty",
		"missing":      "missing",
		"bad name":     "../escape",
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := b.GenerateDataKey(context.Background(), keyRef, nil); !errors.Is(err, keys.ErrRejected) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestNewRefusesAMissingDirectory(t *testing.T) {
	for _, dir := range []string{"", filepath.Join(t.TempDir(), "nope")} {
		if _, err := New(dir); !errors.Is(err, keys.ErrRejected) {
			t.Fatalf("got %v", err)
		}
	}
	if _, err := (Factory{}).Open(context.Background(), keys.Config{}); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
}

func TestLocalSignsWithEachVersionAndListsThemInOrder(t *testing.T) {
	dir := t.TempDir()
	second := writeSigningKey(t, dir, 2, keys.ES256)
	first := writeSigningKey(t, dir, 1, keys.ES256)
	b := newBackend(t, dir)
	ctx := context.Background()

	versions, err := b.ListVersions(ctx, ring)
	if err != nil || len(versions) != 2 {
		t.Fatalf("got %+v, %v", versions, err)
	}
	firstKID, _ := keys.BuildKeyID(first)
	secondKID, _ := keys.BuildKeyID(second)
	if versions[0].KID != firstKID || versions[1].KID != secondKID {
		t.Fatalf("versions out of order: %+v", versions)
	}
	input := []byte("header.payload")
	for _, v := range versions {
		sig, err := b.Sign(ctx, ring, v.KID, input)
		if err != nil {
			t.Fatal(err)
		}
		if kid, _ := keys.BuildKeyID(v.PublicKey); kid != v.KID || v.CreatedAt.IsZero() {
			t.Fatalf("bad version %+v", v)
		}
		verifySignature(t, v, input, sig)
	}
}

func verifySignature(t *testing.T, v keys.SigningKeyVersion, input, sig []byte) {
	t.Helper()
	pub, ok := v.PublicKey.(*ecdsa.PublicKey)
	digest := sha256.Sum256(input)
	r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
	if !ok || len(sig) != 64 || !ecdsa.Verify(pub, digest[:], r, s) {
		t.Fatal("ES256 signature does not verify")
	}
}

func TestLocalRefusesAnEd25519KeyFile(t *testing.T) {
	dir := t.TempDir()
	writeSigningKey(t, dir, 1, "EdDSA")
	if _, err := newBackend(t, dir).ListVersions(context.Background(), ring); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
}

func TestLocalSigningRefusals(t *testing.T) {
	dir := t.TempDir()
	writeSigningKey(t, dir, 1, keys.ES256)
	if err := os.WriteFile(filepath.Join(dir, ring, "v3.pem"), []byte("not pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if _, err := newBackend(t, dir).ListVersions(ctx, ring); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("a broken file must fail the ring: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, ring, "v3.pem")); err != nil {
		t.Fatal(err)
	}
	b := newBackend(t, dir)

	if err := b.EnsureRing(ctx, ring, keys.ES256); err != nil {
		t.Fatal(err)
	}
	if err := b.EnsureRing(ctx, ring, "EdDSA"); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
	if err := b.EnsureRing(ctx, "missing", keys.ES256); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
	if _, err := b.Rotate(ctx, ring); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
	if _, err := b.Sign(ctx, ring, "unknown-kid", []byte("x")); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
	if _, err := b.Sign(ctx, "missing", "kid", []byte("x")); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
}

type cipherVector struct {
	Name       string            `json:"name"`
	KeyRef     string            `json:"key_ref"`
	Masters    map[string]string `json:"masters"`
	Purpose    string            `json:"purpose"`
	TenantID   string            `json:"tenant_id"`
	Plaintext  string            `json:"plaintext"`
	Ciphertext string            `json:"ciphertext"`
}

func TestConformanceVectorsOpen(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "conformance", "cipher-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors []cipherVector
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) == 0 {
		t.Fatal("no vectors")
	}
	for _, v := range vectors {
		t.Run(v.Name, func(t *testing.T) {
			dir := t.TempDir()
			for version, master := range v.Masters {
				n, _ := strconv.Atoi(version)
				decoded, _ := base64.StdEncoding.DecodeString(master)
				writeMaster(t, dir, v.KeyRef, n, decoded)
			}
			k, err := keys.New(newBackend(t, dir), keys.Config{CipherKey: v.KeyRef})
			if err != nil {
				t.Fatal(err)
			}

			got, err := k.Cipher().Decrypt(context.Background(), keys.CipherContext{Purpose: v.Purpose, TenantID: v.TenantID}, v.Ciphertext)

			if err != nil || string(got) != v.Plaintext {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}
