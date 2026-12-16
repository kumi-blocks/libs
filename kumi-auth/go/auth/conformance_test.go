package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"go.yaml.in/yaml/v3"
)

var updateConformance = flag.Bool("update", false, "regenerate conformance/tokens.yaml")

const conformanceFile = "tokens.yaml"

type tokenSuite struct {
	Comment  string            `yaml:"comment"`
	Now      time.Time         `yaml:"now"`
	Issuer   string            `yaml:"issuer"`
	Audience string            `yaml:"audience"`
	Leeway   string            `yaml:"leeway"`
	JWKS     string            `yaml:"jwks"`
	Tokens   []tokenCase       `yaml:"tokens"`
	Scopes   []permissionCase  `yaml:"permissions"`
	Formats  []permissionShape `yaml:"permission_formats"`
}

type tokenCase struct {
	Name   string      `yaml:"name"`
	Token  string      `yaml:"token"`
	Expect tokenExpect `yaml:"expect"`
}

type tokenExpect struct {
	Code     string   `yaml:"code,omitempty"`
	TID      string   `yaml:"tid,omitempty"`
	Subject  string   `yaml:"sub,omitempty"`
	ClientID string   `yaml:"client_id,omitempty"`
	Scopes   []string `yaml:"scopes,omitempty,flow"`
}

type permissionCase struct {
	Name    string   `yaml:"name"`
	Scopes  []string `yaml:"scopes,flow"`
	Require string   `yaml:"require"`
	Allowed bool     `yaml:"allowed"`
}

type permissionShape struct {
	Permission string `yaml:"permission"`
	Valid      bool   `yaml:"valid"`
}

func TestConformanceTokens(t *testing.T) {
	path := filepath.Join("..", "..", "conformance", conformanceFile)
	if *updateConformance {
		writeSuite(t, path, generateSuite(t))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var suite tokenSuite
	if err = yaml.Unmarshal(raw, &suite); err != nil {
		t.Fatal(err)
	}
	var keys jose.JSONWebKeySet
	if err = json.Unmarshal([]byte(suite.JWKS), &keys); err != nil {
		t.Fatal(err)
	}
	leeway, err := time.ParseDuration(suite.Leeway)
	if err != nil {
		t.Fatal(err)
	}
	v, err := NewVerifier(NewStaticKeySet(keys.Keys...), suite.Issuer, suite.Audience, leeway, WithVerifierClock(clock.NewFake(suite.Now)))
	if err != nil {
		t.Fatal(err)
	}
	if len(suite.Tokens) == 0 || len(suite.Scopes) == 0 {
		t.Fatal("empty suite")
	}
	runTokenCases(t, v, suite.Tokens)
	runPermissionCases(t, suite)
}

func runTokenCases(t *testing.T, v *Verifier, cases []tokenCase) {
	for _, tc := range cases {
		t.Run("token/"+tc.Name, func(t *testing.T) {
			claims, err := v.Verify(context.Background(), tc.Token)
			if tc.Expect.Code != "" {
				e, ok := errs.As(err)
				if !ok || string(e.Code()) != tc.Expect.Code {
					t.Fatalf("want %s, got %v", tc.Expect.Code, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if claims.TenantID.String() != tc.Expect.TID || claims.Subject != tc.Expect.Subject || claims.ClientID != tc.Expect.ClientID || !slices.Equal(claims.Scopes, tc.Expect.Scopes) {
				t.Fatalf("claims = %+v, want %+v", claims, tc.Expect)
			}
		})
	}
}

func runPermissionCases(t *testing.T, suite tokenSuite) {
	for _, tc := range suite.Scopes {
		t.Run("permission/"+tc.Name, func(t *testing.T) {
			if got := (Claims{Scopes: tc.Scopes}).Allows(Permission(tc.Require)); got != tc.Allowed {
				t.Fatalf("allowed = %v", got)
			}
		})
	}
	for _, tc := range suite.Formats {
		if _, err := ParsePermission(tc.Permission); (err == nil) != tc.Valid {
			t.Errorf("permission %q valid = %v", tc.Permission, err == nil)
		}
	}
}

func newSeededEd25519(kid, seed string) testSigner {
	sum := sha256.Sum256([]byte(seed))
	priv := ed25519.NewKeyFromSeed(sum[:])
	return testSigner{kid: kid, alg: jose.EdDSA, key: priv, pub: priv.Public()}
}

func newSeededES256(kid, seed string) testSigner {
	sum := sha256.Sum256([]byte(seed))
	curve := elliptic.P256()
	d := new(big.Int).SetBytes(sum[:])
	d.Mod(d, new(big.Int).Sub(curve.Params().N, big.NewInt(1)))
	d.Add(d, big.NewInt(1))
	priv, err := ecdsa.ParseRawPrivateKey(curve, d.FillBytes(make([]byte, 32)))
	if err != nil {
		panic(err)
	}
	return testSigner{kid: kid, alg: jose.ES256, key: priv, pub: &priv.PublicKey}
}

func generateSuite(t *testing.T) tokenSuite {
	t.Helper()
	ed := newSeededEd25519(testKeyID(1), "kumi-auth-conformance-ed")
	ec := newSeededES256(testKeyID(2), "kumi-auth-conformance-ec")
	forger := newSeededEd25519(testKeyID(1), "kumi-auth-conformance-forger")
	stranger := newSeededEd25519(testKeyID(9), "kumi-auth-conformance-stranger")
	otherTenant := newSeededEd25519(BuildKeyID(parseTestID("01990000-0000-7000-8000-00000000000b"), 1), "kumi-auth-conformance-other-tenant")
	legacy := newSeededEd25519("conformance-legacy", "kumi-auth-conformance-legacy")
	noVersion := newSeededEd25519(testTenant.String(), "kumi-auth-conformance-no-version")
	jwks, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{ed.toJWK(), ec.toJWK(), otherTenant.toJWK(), legacy.toJWK(), noVersion.toJWK()}})
	if err != nil {
		t.Fatal(err)
	}
	spec := func(change func(*tokenSpec)) tokenSpec {
		s := defaultSpec()
		change(&s)
		return s
	}
	at := func(d time.Duration) *time.Time {
		v := testNow.Add(d)
		return &v
	}
	ok := tokenExpect{TID: testTenant.String(), Subject: "user-1", ClientID: "cli", Scopes: []string{"ledger:transactions:write", "ledger:transactions:read"}}
	unauthenticated := tokenExpect{Code: string(errs.Unauthenticated.Code)}
	pub := []byte(ed.pub.(ed25519.PublicKey))
	cases := []tokenCase{
		{"valid EdDSA, kid of the token tenant", ed.sign(t, defaultSpec()), ok},
		{"valid ES256", ec.sign(t, defaultSpec()), ok},
		{"audience list containing the expected one", ed.sign(t, spec(func(s *tokenSpec) { s.audience = []string{"other", testAudience} })), ok},
		{"expired inside the leeway", ed.sign(t, spec(func(s *tokenSpec) { s.expiry = at(-10 * time.Second) })), ok},
		{"nbf inside the leeway", ed.sign(t, spec(func(s *tokenSpec) { s.nbf = testNow.Add(10 * time.Second) })), ok},
		{"forged signature, same kid", forger.sign(t, defaultSpec()), unauthenticated},
		{"unknown kid", stranger.sign(t, defaultSpec()), unauthenticated},
		{"kid of another tenant", otherTenant.sign(t, defaultSpec()), unauthenticated},
		{"kid without tenant and version", legacy.sign(t, defaultSpec()), unauthenticated},
		{"kid without version", noVersion.sign(t, defaultSpec()), unauthenticated},
		{"alg none without signature", buildUnsignedToken(t, map[string]any{"alg": "none", "kid": ed.kid}, ""), unauthenticated},
		{"alg none with fake signature", buildUnsignedToken(t, map[string]any{"alg": "none", "kid": ed.kid}, "unsigned"), unauthenticated},
		{"HS256 signed with the public key", signHS256(t, pub, ed.kid), unauthenticated},
		{"RS256 header", buildUnsignedToken(t, map[string]any{"alg": "RS256", "kid": ed.kid}, "c2lnbmF0dXJl"), unauthenticated},
		{"EdDSA header on the ES256 key", buildUnsignedToken(t, map[string]any{"alg": "EdDSA", "kid": ec.kid}, "c2lnbmF0dXJl"), unauthenticated},
		{"tampered payload", tamperPayload(t, ed.sign(t, defaultSpec())), unauthenticated},
		{"expired past the leeway", ed.sign(t, spec(func(s *tokenSpec) { s.expiry = at(-time.Minute) })), unauthenticated},
		{"nbf past the leeway", ed.sign(t, spec(func(s *tokenSpec) { s.nbf = testNow.Add(time.Minute) })), unauthenticated},
		{"no exp", ed.sign(t, spec(func(s *tokenSpec) { s.noExp = true })), unauthenticated},
		{"wrong audience", ed.sign(t, spec(func(s *tokenSpec) { s.audience = []string{"hashira"} })), unauthenticated},
		{"no audience", ed.sign(t, spec(func(s *tokenSpec) { s.audience = nil })), unauthenticated},
		{"wrong issuer", ed.sign(t, spec(func(s *tokenSpec) { s.issuer = "https://evil.example" })), unauthenticated},
		{"no tid", ed.sign(t, spec(func(s *tokenSpec) { s.tid = "" })), unauthenticated},
		{"tid is not a uuid", ed.sign(t, spec(func(s *tokenSpec) { s.tid = "acme" })), unauthenticated},
		{"nil tid", ed.sign(t, spec(func(s *tokenSpec) { s.tid = "00000000-0000-0000-0000-000000000000" })), unauthenticated},
		{"not a jwt", "not-a-token", unauthenticated},
		{"empty", "", unauthenticated},
	}
	return tokenSuite{
		Comment:  "Generated by `go test ./auth -run TestConformanceTokens -update` in libs/kumi-auth/go. Every implementation verifies each token with this JWKS, issuer, audience and leeway at the instant `now`, then checks the result.",
		Now:      testNow,
		Issuer:   testIssuer,
		Audience: testAudience,
		Leeway:   testLeeway.String(),
		JWKS:     string(jwks),
		Tokens:   cases,
		Scopes: []permissionCase{
			{"exact scope", []string{"ledger:transactions:write"}, "ledger:transactions:write", true},
			{"one of many", []string{"ledger:ledgers:read", "ledger:transactions:write"}, "ledger:transactions:write", true},
			{"write does not grant read", []string{"ledger:transactions:write"}, "ledger:transactions:read", false},
			{"read does not grant write", []string{"ledger:transactions:read"}, "ledger:transactions:write", false},
			{"no scopes", nil, "ledger:transactions:read", false},
			{"no wildcard", []string{"ledger:*"}, "ledger:transactions:read", false},
			{"no prefix match", []string{"ledger:transactions"}, "ledger:transactions:read", false},
			{"case sensitive", []string{"LEDGER:TRANSACTIONS:READ"}, "ledger:transactions:read", false},
			{"empty requirement denies", []string{""}, "", false},
		},
		Formats: []permissionShape{
			{"ledger:transactions:write", true},
			{"ledger:read", true},
			{"a_b:c1", true},
			{"ledger", false},
			{"Ledger:read", false},
			{"ledger:", false},
			{":read", false},
			{"ledger:*", false},
			{"ledger::read", false},
			{"ledger:read ", false},
			{"", false},
		},
	}
}

func writeSuite(t *testing.T, path string, suite tokenSuite) {
	t.Helper()
	var b strings.Builder
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(suite); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}
