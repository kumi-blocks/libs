package keys_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
	"github.com/kumi-blocks/libs/kumi-keys/go/keys/keystest"
	"github.com/kumi-blocks/libs/kumi-keys/go/keys/localkey"
)

const (
	tenantOne = "01900000-0000-7000-8000-000000000001"
	tenantTwo = "01900000-0000-7000-8000-000000000002"
)

var totpOne = keys.CipherContext{Purpose: "totp", TenantID: tenantOne}

func TestCipherOpensWhatItSeals(t *testing.T) {
	k, _ := keystest.NewKeys(t, "kagi-totp")
	ctx := context.Background()

	ciphertext, err := k.Cipher().Encrypt(ctx, totpOne, []byte("JBSWY3DPEHPK3PXP"))
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := k.Cipher().Decrypt(ctx, totpOne, ciphertext)

	if err != nil || string(plaintext) != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("got %q, %v", plaintext, err)
	}
	if !strings.HasPrefix(ciphertext, "kk1.fake.") || strings.Count(ciphertext, ".") != 4 {
		t.Fatalf("unexpected format %q", ciphertext)
	}
}

func TestCipherDoesNotOpenUnderAnotherContext(t *testing.T) {
	k, _ := keystest.NewKeys(t, "kagi-totp")
	ctx := context.Background()
	ciphertext, err := k.Cipher().Encrypt(ctx, totpOne, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}

	for name, cc := range map[string]keys.CipherContext{
		"other tenant":  {Purpose: "totp", TenantID: tenantTwo},
		"other purpose": {Purpose: "webhook-secret", TenantID: tenantOne},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := k.Cipher().Decrypt(ctx, cc, ciphertext); !errors.Is(err, keys.ErrInvalidCiphertext) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestCipherRejectsTamperedOrForeignCiphertext(t *testing.T) {
	k, _ := keystest.NewKeys(t, "kagi-totp")
	ctx := context.Background()
	ciphertext, err := k.Cipher().Encrypt(ctx, totpOne, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(ciphertext, ".")
	sealed, _ := base64.RawURLEncoding.DecodeString(parts[4])
	sealed[len(sealed)-1] ^= 1
	parts[4] = base64.RawURLEncoding.EncodeToString(sealed)

	for name, bad := range map[string]string{
		"flipped tag":  strings.Join(parts, "."),
		"vault format": "vault:v1:abcd",
		"short":        "kk1.fake.a.b",
		"bad base64":   "kk1.fake.%%%.b.c",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := k.Cipher().Decrypt(ctx, totpOne, bad); !errors.Is(err, keys.ErrInvalidCiphertext) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestCipherRejectsAnIncompleteContext(t *testing.T) {
	k, _ := keystest.NewKeys(t, "kagi-totp")

	for name, cc := range map[string]keys.CipherContext{
		"no tenant":   {Purpose: "totp"},
		"no purpose":  {TenantID: tenantOne},
		"pipe in use": {Purpose: "to|tp", TenantID: tenantOne},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := k.Cipher().Encrypt(context.Background(), cc, []byte("x")); !errors.Is(err, keys.ErrRejected) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestCipherNeedsACipherKeyToEncrypt(t *testing.T) {
	k, _ := keystest.NewKeys(t, "")

	if _, err := k.Cipher().Encrypt(context.Background(), totpOne, []byte("x")); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
}

func TestCipherReportsAnUnavailableProvider(t *testing.T) {
	k, fake := keystest.NewKeys(t, "kagi-totp")
	fake.SetUnavailable(true)

	if _, err := k.Cipher().Encrypt(context.Background(), totpOne, []byte("x")); !errors.Is(err, keys.ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
}

func TestCipherKeepsOpenDataKeysInTheCache(t *testing.T) {
	k, fake := keystest.NewKeys(t, "kagi-totp")
	ctx := context.Background()
	ciphertext, err := k.Cipher().Encrypt(ctx, totpOne, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = k.Cipher().Decrypt(ctx, totpOne, ciphertext); err != nil {
		t.Fatal(err)
	}
	fake.SetUnavailable(true)

	got, err := k.Cipher().Decrypt(ctx, totpOne, ciphertext)

	if err != nil || string(got) != "secret" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestCipherSkipsTheCacheWhenTTLIsZero(t *testing.T) {
	fake := keystest.New()
	cipher, err := keys.NewEnvelopeCipher(fake, "kagi-totp", 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ciphertext, err := cipher.Encrypt(ctx, totpOne, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cipher.Decrypt(ctx, totpOne, ciphertext); err != nil {
		t.Fatal(err)
	}
	fake.SetUnavailable(true)

	if _, err := cipher.Decrypt(ctx, totpOne, ciphertext); !errors.Is(err, keys.ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
}

func TestNeedsRewrapAfterTheDataKeyRotates(t *testing.T) {
	k, fake := keystest.NewKeys(t, "kagi-totp")
	ctx := context.Background()
	old, err := k.Cipher().Encrypt(ctx, totpOne, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if k.Cipher().NeedsRewrap(old) {
		t.Fatal("fresh ciphertext needs no rewrap")
	}

	fake.RotateDataKey("kagi-totp")

	if !k.Cipher().NeedsRewrap(old) {
		t.Fatal("ciphertext under the old version needs a rewrap")
	}
	if got, err := k.Cipher().Decrypt(ctx, totpOne, old); err != nil || string(got) != "secret" {
		t.Fatalf("old version must still open: %q, %v", got, err)
	}
	if !k.Cipher().NeedsRewrap("vault:v1:legacy") {
		t.Fatal("a legacy ciphertext needs a rewrap")
	}
}

func TestFallbackProviderOpensWhatTheOldProviderSealed(t *testing.T) {
	ctx := context.Background()
	oldKeys, _ := keystest.NewKeys(t, "kagi-totp")
	fake := oldKeys.Signer().(*keystest.Fake)
	ciphertext, err := oldKeys.Cipher().Encrypt(ctx, totpOne, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	local := newLocalBackend(t, "kagi-totp")

	moved, err := keys.New(local, keys.Config{CipherKey: "kagi-totp"}, fake)
	if err != nil {
		t.Fatal(err)
	}
	got, err := moved.Cipher().Decrypt(ctx, totpOne, ciphertext)

	if err != nil || string(got) != "secret" {
		t.Fatalf("got %q, %v", got, err)
	}
	if !moved.Cipher().NeedsRewrap(ciphertext) {
		t.Fatal("ciphertext of the fallback provider needs a rewrap")
	}
	rewrapped, err := moved.Cipher().Encrypt(ctx, totpOne, got)
	if err != nil || !strings.HasPrefix(rewrapped, "kk1.local.") || moved.Cipher().NeedsRewrap(rewrapped) {
		t.Fatalf("got %q, %v", rewrapped, err)
	}
}

func TestDecryptRejectsAProviderThatIsNotConfigured(t *testing.T) {
	ctx := context.Background()
	fakeKeys, _ := keystest.NewKeys(t, "kagi-totp")
	ciphertext, err := fakeKeys.Cipher().Encrypt(ctx, totpOne, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	localKeys, err := keys.New(newLocalBackend(t, "kagi-totp"), keys.Config{CipherKey: "kagi-totp"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := localKeys.Cipher().Decrypt(ctx, totpOne, ciphertext); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
}

func TestNewEnvelopeCipherRejectsTwoProvidersWithTheSameName(t *testing.T) {
	if _, err := keys.NewEnvelopeCipher(keystest.New(), "k", 0, keystest.New()); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
	if _, err := keys.NewEnvelopeCipher(nil, "k", 0); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
}

func TestOpenPicksTheFactoryOfTheProvider(t *testing.T) {
	dir := t.TempDir()
	writeMasterKey(t, dir, "kagi-totp", 1)
	cfg, err := keys.ConfigFromLookup(lookupOf(map[string]string{
		"KEYS_PROVIDER":   "local",
		"KEYS_LOCAL_DIR":  dir,
		"KEYS_CIPHER_KEY": "kagi-totp",
	}))
	if err != nil {
		t.Fatal(err)
	}

	k, err := keys.Open(context.Background(), cfg, localkey.Factory{})
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := k.Cipher().Encrypt(context.Background(), totpOne, []byte("x"))
	if err != nil || !strings.HasPrefix(ciphertext, "kk1.local.") {
		t.Fatalf("got %q, %v", ciphertext, err)
	}

	cfg.Provider = "vault"
	if _, err := keys.Open(context.Background(), cfg, localkey.Factory{}); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
}

func TestOpenAddsTheFallbackProvider(t *testing.T) {
	dir := t.TempDir()
	writeMasterKey(t, dir, "kagi-totp", 1)
	cfg := keys.Config{Provider: "local", CipherKey: "kagi-totp", Local: keys.LocalConfig{Dir: dir}}
	cfg.Fallback = &keys.Config{Provider: "local", Local: keys.LocalConfig{Dir: dir}}

	if _, err := keys.Open(context.Background(), cfg, localkey.Factory{}); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("a fallback with the primary's name must be refused: %v", err)
	}

	cfg.Fallback.Local.Dir = ""
	if _, err := keys.Open(context.Background(), cfg, localkey.Factory{}); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("a fallback that does not open must fail: %v", err)
	}
}

func newLocalBackend(t *testing.T, keyName string) *localkey.Backend {
	t.Helper()
	dir := t.TempDir()
	writeMasterKey(t, dir, keyName, 1)
	b, err := localkey.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeMasterKey(t *testing.T, dir, name string, version int) {
	t.Helper()
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(path, "v"+string(rune('0'+version)))
	if err := os.WriteFile(file, []byte(base64.StdEncoding.EncodeToString(master)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func lookupOf(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	}
}
