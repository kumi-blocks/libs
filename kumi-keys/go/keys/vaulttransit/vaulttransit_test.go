package vaulttransit

import (
	"context"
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
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
)

func verifySignature(v keys.SigningKeyVersion, input, sig []byte) error {
	switch pub := v.PublicKey.(type) {
	case ed25519.PublicKey:
		if !ed25519.Verify(pub, input, sig) {
			return errors.New("EdDSA signature does not verify")
		}
	case *ecdsa.PublicKey:
		digest := sha256.Sum256(input)
		if len(sig) != 64 || !ecdsa.Verify(pub, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
			return errors.New("ES256 signature does not verify")
		}
	default:
		return errors.New("unexpected key type")
	}
	return nil
}

type fakeVault struct {
	t        *testing.T
	status   int
	keyType  string
	versions map[string]versionResponse
	privates map[int]any
	latest   int
}

func newFakeVault(t *testing.T, keyType string) *fakeVault {
	f := &fakeVault{t: t, keyType: keyType, versions: map[string]versionResponse{}, privates: map[int]any{}}
	f.addVersion()
	return f
}

func (f *fakeVault) addVersion() {
	f.latest++
	var priv any
	var encoded string
	if f.keyType == typeEd25519 {
		edPub, edPriv, _ := ed25519.GenerateKey(rand.Reader)
		priv = edPriv
		encoded = base64.StdEncoding.EncodeToString(edPub)
	} else {
		ecPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		priv = ecPriv
		der, _ := x509.MarshalPKIXPublicKey(&ecPriv.PublicKey)
		encoded = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	}
	f.privates[f.latest] = priv
	f.versions[itoa(f.latest)] = versionResponse{PublicKey: encoded, CreationTime: time.Date(2026, 12, 16, 10, f.latest, 0, 0, time.UTC)}
}

func itoa(n int) string { return string(rune('0' + n)) }

func (f *fakeVault) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	if r.Header.Get("X-Vault-Token") != "root" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case "/v1/transit/keys/ring":
		keysJSON := map[string]any{}
		for n, v := range f.versions {
			keysJSON[n] = v
		}
		writeJSON(w, map[string]any{"data": map[string]any{"type": f.keyType, "latest_version": f.latest, "keys": keysJSON}})
	case "/v1/transit/sign/ring":
		var body struct {
			Input      string `json:"input"`
			KeyVersion int    `json:"key_version"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		input, _ := base64.StdEncoding.DecodeString(body.Input)
		var sig []byte
		switch priv := f.privates[body.KeyVersion].(type) {
		case ed25519.PrivateKey:
			sig = ed25519.Sign(priv, input)
		case *ecdsa.PrivateKey:
			digest := sha256.Sum256(input)
			sig, _ = ecdsa.SignASN1(rand.Reader, priv, digest[:])
		}
		writeJSON(w, map[string]any{"data": map[string]any{"signature": "vault:v" + itoa(body.KeyVersion) + ":" + base64.StdEncoding.EncodeToString(sig)}})
	case "/v1/transit/keys/missing":
		w.WriteHeader(http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
	}
}

func newBackendFor(t *testing.T, handler http.Handler) *Backend {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	b, err := New(keys.VaultConfig{Address: srv.URL, Token: "root"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSignAndListAgainstAFakeVault(t *testing.T) {
	for _, keyType := range []string{typeECDSAP256, typeEd25519} {
		t.Run(keyType, func(t *testing.T) {
			fake := newFakeVault(t, keyType)
			fake.addVersion()
			b := newBackendFor(t, fake)
			ctx := context.Background()

			versions, err := b.ListVersions(ctx, "ring")
			if err != nil || len(versions) != 2 || !versions[0].CreatedAt.Before(versions[1].CreatedAt) {
				t.Fatalf("got %+v, %v", versions, err)
			}
			for _, v := range versions {
				sig, err := b.Sign(ctx, "ring", v.KID, []byte("h.p"))
				if err != nil {
					t.Fatal(err)
				}
				if err := verifySignature(v, []byte("h.p"), sig); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestSignFindsAVersionCreatedAfterTheCache(t *testing.T) {
	fake := newFakeVault(t, typeECDSAP256)
	b := newBackendFor(t, fake)
	ctx := context.Background()
	if _, err := b.ListVersions(ctx, "ring"); err != nil {
		t.Fatal(err)
	}
	fake.addVersion()
	b.refresh = time.Hour
	fresh := newBackendFor(t, fake)
	versions, _ := fresh.ListVersions(ctx, "ring")

	if _, err := b.Sign(ctx, "ring", versions[1].KID, []byte("x")); err != nil {
		t.Fatalf("an unknown kid must reload the key: %v", err)
	}
	if _, err := b.Sign(ctx, "ring", "nope", []byte("x")); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
}

func TestStatusesMapToTheTypedErrors(t *testing.T) {
	for code, want := range map[int]error{
		http.StatusServiceUnavailable: keys.ErrUnavailable,
		http.StatusTooManyRequests:    keys.ErrUnavailable,
		http.StatusForbidden:          keys.ErrRejected,
	} {
		fake := newFakeVault(t, typeECDSAP256)
		fake.status = code
		b := newBackendFor(t, fake)

		if _, err := b.ListVersions(context.Background(), "ring"); !errors.Is(err, want) {
			t.Fatalf("%d: got %v", code, err)
		}
	}
}

func TestAnUnreachableVaultIsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	b, err := New(keys.VaultConfig{Address: srv.URL, Token: "root"})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := b.GenerateDataKey(context.Background(), "k", []byte("a")); !errors.Is(err, keys.ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
}

func TestUnwrapMapsABadRequestToAnInvalidCiphertext(t *testing.T) {
	b := newBackendFor(t, newFakeVault(t, typeAES256))

	if _, err := b.UnwrapDataKey(context.Background(), "k", []byte("vault:v1:abc"), []byte("a")); !errors.Is(err, keys.ErrInvalidCiphertext) {
		t.Fatalf("got %v", err)
	}
	if _, err := b.UnwrapDataKey(context.Background(), "k", []byte("local"), []byte("a")); !errors.Is(err, keys.ErrInvalidCiphertext) {
		t.Fatalf("got %v", err)
	}
	if b.IsCurrentDataKey("k", []byte("local")) {
		t.Fatal("a foreign wrapped key is never current")
	}
}

func TestRefusals(t *testing.T) {
	b := newBackendFor(t, newFakeVault(t, typeAES256))
	ctx := context.Background()

	if _, err := b.ListVersions(ctx, "ring"); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("an AES key is not a signing key: %v", err)
	}
	if _, err := b.ListVersions(ctx, "missing"); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
	if _, err := b.ListVersions(ctx, "../sys"); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
	if err := b.EnsureRing(ctx, "ring", keys.Algorithm("RS256")); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
	if err := b.EnsureRing(ctx, "ring", keys.ES256); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("an AES key cannot become a signing ring: %v", err)
	}
	for _, cfg := range []keys.VaultConfig{{}, {Address: "not a url", Token: "t"}} {
		if _, err := New(cfg); !errors.Is(err, keys.ErrRejected) {
			t.Fatalf("got %v", err)
		}
	}
	if _, err := (Factory{}).Open(ctx, keys.Config{}); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
}

func TestDecodeSignatureRefusesGarbage(t *testing.T) {
	for name, sig := range map[string]string{
		"no prefix":     "abc",
		"not base64":    "vault:v1:%%%",
		"short ed25519": "vault:v1:" + base64.StdEncoding.EncodeToString([]byte("x")),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeSignature(typeEd25519, sig); !errors.Is(err, keys.ErrRejected) {
				t.Fatalf("got %v", err)
			}
		})
	}
	if _, err := parsePublicKey(typeECDSAP256, "not pem"); err == nil {
		t.Fatal("bad PEM must fail")
	}
	if _, err := parsePublicKey(typeEd25519, "AAAA"); err == nil {
		t.Fatal("short Ed25519 key must fail")
	}
}
