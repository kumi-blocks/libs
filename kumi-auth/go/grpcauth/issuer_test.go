package grpcauth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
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
	key *ecdsa.PrivateKey
}

func newTestIssuer(t *testing.T) testIssuerKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return testIssuerKey{key: key}
}

func (i testIssuerKey) newVerifier(t *testing.T) *auth.Verifier {
	t.Helper()
	jwk := jose.JSONWebKey{Key: &i.key.PublicKey, KeyID: testKeyID, Algorithm: string(jose.ES256), Use: "sig"}
	v, err := auth.NewVerifier(auth.NewStaticKeySet(jwk), testIssuer, testAudience, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (i testIssuerKey) signToken(t *testing.T, tenantID ids.UUID, scopes ...string) string {
	t.Helper()
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: i.key, KeyID: testKeyID}},
		(&jose.SignerOptions{}).WithType(auth.AccessTokenType),
	)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	raw, err := jwt.Signed(signer).Claims(map[string]any{
		"iss":            testIssuer,
		"aud":            testAudience,
		"sub":            "grpcauth-user",
		"tid":            tenantID.String(),
		"iat":            now.Unix(),
		"exp":            now.Add(time.Hour).Unix(),
		"scope":          strings.Join(scopes, " "),
		auth.CallerClaim: string(auth.CallerApp),
	}).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
