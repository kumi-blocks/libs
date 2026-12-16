package grpcauth

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

const (
	testIssuer   = "https://issuer.grpcauth.test"
	testAudience = "grpcauth-test"
	testKeyID    = "grpcauth-test-key"
)

type testIssuerKey struct {
	key ed25519.PrivateKey
	pub ed25519.PublicKey
}

func newTestIssuer(t *testing.T) testIssuerKey {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return testIssuerKey{key: key, pub: pub}
}

func (i testIssuerKey) newVerifier(t *testing.T) *auth.Verifier {
	t.Helper()
	jwk := jose.JSONWebKey{Key: i.pub, KeyID: testKeyID, Algorithm: string(jose.EdDSA), Use: "sig"}
	v, err := auth.NewVerifier(auth.NewStaticKeySet(jwk), testIssuer, testAudience, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (i testIssuerKey) signToken(t *testing.T, tenantID ids.UUID, scopes ...string) string {
	t.Helper()
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.EdDSA, Key: jose.JSONWebKey{Key: i.key, KeyID: testKeyID}},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	raw, err := jwt.Signed(signer).Claims(map[string]any{
		"iss":   testIssuer,
		"aud":   testAudience,
		"sub":   "grpcauth-user",
		"tid":   tenantID.String(),
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
		"scope": strings.Join(scopes, " "),
	}).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
