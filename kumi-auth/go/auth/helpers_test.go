package auth

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"maps"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const (
	testIssuer   = "https://issuer.test"
	testAudience = "kura"
	testLeeway   = 30 * time.Second
)

var (
	testNow    = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	testTenant = parseTestID("01990000-0000-7000-8000-00000000000a")
)

func parseTestID(s string) ids.UUID {
	id, err := ids.Parse(s)
	if err != nil {
		panic(err)
	}
	return id
}

func testKeyID(version int) string { return BuildKeyID(testTenant, version) }

type testSigner struct {
	kid string
	alg jose.SignatureAlgorithm
	key any
	pub any
}

func newEd25519Signer(t *testing.T, kid string) testSigner {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return testSigner{kid: kid, alg: jose.EdDSA, key: priv, pub: pub}
}

func newES256Signer(t *testing.T, kid string) testSigner {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return testSigner{kid: kid, alg: jose.ES256, key: priv, pub: &priv.PublicKey}
}

func newRSASigner(t *testing.T, kid string, alg jose.SignatureAlgorithm, bits int) testSigner {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	return testSigner{kid: kid, alg: alg, key: priv, pub: &priv.PublicKey}
}

func newES384Signer(t *testing.T, kid string) testSigner {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return testSigner{kid: kid, alg: jose.ES384, key: priv, pub: &priv.PublicKey}
}

func toJWKs(signers []testSigner) []jose.JSONWebKey {
	keys := make([]jose.JSONWebKey, 0, len(signers))
	for _, s := range signers {
		keys = append(keys, s.toJWK())
	}
	return keys
}

func (s testSigner) toJWK() jose.JSONWebKey {
	return jose.JSONWebKey{Key: s.pub, KeyID: s.kid, Algorithm: string(s.alg), Use: "sig"}
}

type tokenSpec struct {
	tid      string
	scope    string
	clientID string
	issuer   string
	audience []string
	expiry   *time.Time
	noExp    bool
	nbf      time.Time
	extra    map[string]any
	drop     []string
}

func defaultSpec() tokenSpec {
	return tokenSpec{
		tid:      testTenant.String(),
		scope:    "ledger:transactions:write ledger:transactions:read",
		clientID: "cli",
		issuer:   testIssuer,
		audience: []string{testAudience},
	}
}

func (s testSigner) sign(t *testing.T, spec tokenSpec) string {
	t.Helper()
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: s.alg, Key: jose.JSONWebKey{Key: s.key, KeyID: s.kid}},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := jwt.Signed(signer).Claims(buildClaims(spec)).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func buildClaims(spec tokenSpec) map[string]any {
	expiry := testNow.Add(time.Hour)
	if spec.expiry != nil {
		expiry = *spec.expiry
	}
	claims := map[string]any{
		"iss":       spec.issuer,
		"aud":       spec.audience,
		"sub":       "user-1",
		"iat":       testNow.Unix(),
		"client_id": spec.clientID,
		"scope":     spec.scope,
	}
	if !spec.noExp {
		claims["exp"] = expiry.Unix()
	}
	if !spec.nbf.IsZero() {
		claims["nbf"] = spec.nbf.Unix()
	}
	if spec.tid != "" {
		claims["tid"] = spec.tid
	}
	for _, name := range spec.drop {
		delete(claims, name)
	}
	maps.Copy(claims, spec.extra)
	return claims
}

func buildUnsignedToken(t *testing.T, header map[string]any, signature string) string {
	t.Helper()
	h, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(buildClaims(defaultSpec()))
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding
	return enc.EncodeToString(h) + "." + enc.EncodeToString(payload) + "." + signature
}

func newTestVerifier(t *testing.T, keys KeySet) *Verifier {
	t.Helper()
	v, err := NewVerifier(keys, testIssuer, testAudience, testLeeway, WithVerifierClock(clock.NewFake(testNow)))
	if err != nil {
		t.Fatal(err)
	}
	return v
}
