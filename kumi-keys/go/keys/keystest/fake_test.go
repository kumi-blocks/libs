package keystest

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
)

func TestFakeRotatesAndSignsWithEachVersion(t *testing.T) {
	fake := New()
	created := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	fake.SetNow(func() time.Time { return created })
	ctx := context.Background()
	if err := fake.EnsureRing(ctx, "ring", keys.ES256); err != nil {
		t.Fatal(err)
	}
	if err := fake.EnsureRing(ctx, "ring", keys.ES256); err != nil {
		t.Fatal(err)
	}

	next, err := fake.Rotate(ctx, "ring")
	if err != nil {
		t.Fatal(err)
	}
	versions, err := fake.ListVersions(ctx, "ring")
	if err != nil || len(versions) != 2 || versions[1].KID != next.KID || !next.CreatedAt.Equal(created) {
		t.Fatalf("got %+v, %v", versions, err)
	}
	for _, v := range versions {
		sig, err := fake.Sign(ctx, "ring", v.KID, []byte("h.p"))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256([]byte("h.p"))
		r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
		if !ecdsa.Verify(v.PublicKey.(*ecdsa.PublicKey), digest[:], r, s) {
			t.Fatal("signature does not verify")
		}
	}
}

func TestFakeSignsEdDSA(t *testing.T) {
	fake := New()
	ctx := context.Background()
	if err := fake.EnsureRing(ctx, "ring", keys.EdDSA); err != nil {
		t.Fatal(err)
	}
	versions, _ := fake.ListVersions(ctx, "ring")

	sig, err := fake.Sign(ctx, "ring", versions[0].KID, []byte("h.p"))

	if err != nil || !ed25519.Verify(versions[0].PublicKey.(ed25519.PublicKey), []byte("h.p"), sig) {
		t.Fatalf("bad EdDSA signature: %v", err)
	}
	if err := fake.EnsureRing(ctx, "ring", keys.ES256); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
}

func TestFakeRefusalsAndOutage(t *testing.T) {
	fake := New()
	ctx := context.Background()
	if _, err := fake.Rotate(ctx, "missing"); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
	if err := fake.EnsureRing(ctx, "ring", keys.ES256); err != nil {
		t.Fatal(err)
	}
	if _, err := fake.Sign(ctx, "ring", "unknown", nil); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
	if _, err := fake.UnwrapDataKey(ctx, "k", []byte{0, 0, 0, 1}, nil); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}

	fake.SetUnavailable(true)

	if err := fake.EnsureRing(ctx, "ring", keys.ES256); !errors.Is(err, keys.ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
	if _, err := fake.ListVersions(ctx, "ring"); !errors.Is(err, keys.ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
	if _, err := fake.UnwrapDataKey(ctx, "k", nil, nil); !errors.Is(err, keys.ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
}

func TestNewKeysWrapsTheFake(t *testing.T) {
	k, fake := NewKeys(t, "kagi-totp")
	cc := keys.CipherContext{Purpose: "totp", TenantID: "t1"}
	ct, err := k.Cipher().Encrypt(context.Background(), cc, []byte("s"))
	if err != nil {
		t.Fatal(err)
	}
	if !fake.IsCurrentDataKey("kagi-totp", []byte{0, 0, 0, 1}) || k.Signer() != fake {
		t.Fatal("NewKeys must use the fake for both ports")
	}
	if got, err := k.Cipher().Decrypt(context.Background(), cc, ct); err != nil || string(got) != "s" {
		t.Fatalf("got %q, %v", got, err)
	}
}
