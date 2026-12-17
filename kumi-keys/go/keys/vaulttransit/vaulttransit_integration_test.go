//go:build integration

package vaulttransit

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
)

func newIntegrationBackend(t *testing.T) *Backend {
	t.Helper()
	addr, token := os.Getenv("KEYS_TEST_VAULT_ADDRESS"), os.Getenv("KEYS_TEST_VAULT_TOKEN")
	if addr == "" || token == "" {
		t.Fatal("KEYS_TEST_VAULT_ADDRESS and KEYS_TEST_VAULT_TOKEN must point to a disposable dev Vault (make test-integration)")
	}
	b, err := New(keys.VaultConfig{Address: addr, Token: token, TransitMount: "transit"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func uniqueName(t *testing.T, prefix string) string {
	t.Helper()
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	return prefix + "-" + hex.EncodeToString(suffix)
}

func createDerivedKey(t *testing.T, b *Backend, name string) {
	t.Helper()
	body := map[string]any{"type": typeAES256, "derived": true}
	if err := b.call(context.Background(), http.MethodPost, []string{"keys", name}, body, nil); err != nil {
		t.Fatal(err)
	}
}

func TestVaultCipherAgainstARealVault(t *testing.T) {
	b := newIntegrationBackend(t)
	keyName := uniqueName(t, "kagi-totp")
	createDerivedKey(t, b, keyName)
	k, err := keys.New(b, keys.Config{CipherKey: keyName})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	one := keys.CipherContext{Purpose: "totp", TenantID: "01900000-0000-7000-8000-000000000001"}
	two := keys.CipherContext{Purpose: "totp", TenantID: "01900000-0000-7000-8000-000000000002"}

	ct, err := k.Cipher().Encrypt(ctx, one, []byte("JBSWY3DPEHPK3PXP"))
	if err != nil || !strings.HasPrefix(ct, "kk1.vault.") {
		t.Fatalf("got %q, %v", ct, err)
	}
	got, err := k.Cipher().Decrypt(ctx, one, ct)
	if err != nil || string(got) != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err = k.Cipher().Decrypt(ctx, two, ct); !errors.Is(err, keys.ErrInvalidCiphertext) {
		t.Fatalf("another tenant must not open it: %v", err)
	}
	if k.Cipher().NeedsRewrap(ct) {
		t.Fatal("fresh ciphertext needs no rewrap")
	}

	if err = b.call(ctx, http.MethodPost, []string{"keys", keyName, "rotate"}, map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	b.refresh = 0

	if !k.Cipher().NeedsRewrap(ct) {
		t.Fatal("ciphertext under v1 needs a rewrap after the rotation")
	}
	fresh, err := keys.NewEnvelopeCipher(b, keyName, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got, err = fresh.Decrypt(ctx, one, ct); err != nil || string(got) != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("v1 must still open: %q, %v", got, err)
	}
}

func TestVaultSigningAgainstARealVault(t *testing.T) {
	for _, alg := range []keys.Algorithm{keys.ES256, keys.EdDSA} {
		t.Run(string(alg), func(t *testing.T) {
			b := newIntegrationBackend(t)
			ring := uniqueName(t, "kumi-token-signing")
			ctx := context.Background()

			if err := b.EnsureRing(ctx, ring, alg); err != nil {
				t.Fatal(err)
			}
			if err := b.EnsureRing(ctx, ring, alg); err != nil {
				t.Fatalf("EnsureRing must be idempotent: %v", err)
			}
			next, err := b.Rotate(ctx, ring)
			if err != nil {
				t.Fatal(err)
			}
			versions, err := b.ListVersions(ctx, ring)
			if err != nil || len(versions) != 2 || versions[1].KID != next.KID || versions[0].KID == next.KID {
				t.Fatalf("got %+v, %v", versions, err)
			}
			assertEveryVersionSigns(t, b, ring, versions)
			if err := b.EnsureRing(ctx, ring, otherAlgorithm(alg)); !errors.Is(err, keys.ErrRejected) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestVaultRefusesAWrongToken(t *testing.T) {
	b := newIntegrationBackend(t)
	b.token = "not-a-token"

	_, _, err := b.GenerateDataKey(context.Background(), "anything", []byte("x"))

	if !errors.Is(err, keys.ErrRejected) || bytes.Contains([]byte(err.Error()), []byte("not-a-token")) {
		t.Fatalf("got %v", err)
	}
}

func assertEveryVersionSigns(t *testing.T, b *Backend, ring string, versions []keys.SigningKeyVersion) {
	t.Helper()
	input := []byte("eyJhbGciOiJFUzI1NiJ9.eyJzdWIiOiJ4In0")
	for _, v := range versions {
		sig, err := b.Sign(context.Background(), ring, v.KID, input)
		if err != nil {
			t.Fatal(err)
		}
		if err := verifySignature(v, input, sig); err != nil {
			t.Fatal(err)
		}
	}
}

func otherAlgorithm(alg keys.Algorithm) keys.Algorithm {
	if alg == keys.EdDSA {
		return keys.ES256
	}
	return keys.EdDSA
}
