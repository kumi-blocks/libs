package keys_test

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"testing"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
)

func TestBuildKeyIDIsTheRFC7638Thumbprint(t *testing.T) {
	ecKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	edPub, _, _ := ed25519.GenerateKey(rand.Reader)
	enc := base64.RawURLEncoding
	point, _ := ecKey.PublicKey.ECDH()
	raw := point.Bytes()

	for name, tc := range map[string]struct {
		pub any
		jwk map[string]string
	}{
		"P-256":   {&ecKey.PublicKey, map[string]string{"crv": "P-256", "kty": "EC", "x": enc.EncodeToString(raw[1:33]), "y": enc.EncodeToString(raw[33:])}},
		"Ed25519": {edPub, map[string]string{"crv": "Ed25519", "kty": "OKP", "x": enc.EncodeToString(edPub)}},
	} {
		t.Run(name, func(t *testing.T) {
			canonical, _ := json.Marshal(tc.jwk)
			sum := sha256.Sum256(canonical)

			kid, err := keys.BuildKeyID(tc.pub)

			if err != nil || kid != enc.EncodeToString(sum[:]) {
				t.Fatalf("got %q, %v", kid, err)
			}
		})
	}
}

func TestBuildKeyIDRefusesOtherKeys(t *testing.T) {
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)

	for name, pub := range map[string]any{"P-384": &p384.PublicKey, "RSA": &rsaKey.PublicKey} {
		t.Run(name, func(t *testing.T) {
			if _, err := keys.BuildKeyID(pub); !errors.Is(err, keys.ErrRejected) {
				t.Fatalf("got %v", err)
			}
			if _, err := keys.ReadAlgorithm(pub); !errors.Is(err, keys.ErrRejected) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestConvertES256SignatureFromDERGivesAVerifiableJOSESignature(t *testing.T) {
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	digest := sha256.Sum256([]byte("header.payload"))
	der, err := ecdsa.SignASN1(rand.Reader, priv, digest[:])
	if err != nil {
		t.Fatal(err)
	}

	sig, err := keys.ConvertES256SignatureFromDER(der)

	if err != nil || len(sig) != 64 {
		t.Fatalf("got %d bytes, %v", len(sig), err)
	}
	r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(&priv.PublicKey, digest[:], r, s) {
		t.Fatal("signature does not verify")
	}
}

func TestConvertES256SignatureFromDERRefusesGarbage(t *testing.T) {
	if _, err := keys.ConvertES256SignatureFromDER([]byte{0x30, 0x01}); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
	big257 := new(big.Int).Lsh(big.NewInt(1), 257)
	if _, err := keys.EncodeES256Signature(big257, big.NewInt(1)); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
}

func TestParseAlgorithm(t *testing.T) {
	for _, s := range []string{"ES256", "EdDSA"} {
		if alg, err := keys.ParseAlgorithm(s); err != nil || string(alg) != s {
			t.Fatalf("got %q, %v", alg, err)
		}
	}
	if _, err := keys.ParseAlgorithm("HS256"); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("got %v", err)
	}
}
