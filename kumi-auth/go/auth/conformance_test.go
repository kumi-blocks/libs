package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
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
	Revoked  revocationSuite   `yaml:"revocation"`
}

type revocationSuite struct {
	Comment  string            `yaml:"comment"`
	Lookback string            `yaml:"lookback"`
	Entries  []revocationEntry `yaml:"entries"`
	Tokens   []tokenCase       `yaml:"tokens"`
}

type revocationEntry struct {
	TenantID  string    `yaml:"tenant_id"`
	Subject   string    `yaml:"subject,omitempty"`
	ClientID  string    `yaml:"client_id,omitempty"`
	NotBefore time.Time `yaml:"not_before"`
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
	ed := newSeededEd25519("conformance-ed", "kumi-auth-conformance-ed")
	ec := newSeededES256("conformance-ec", "kumi-auth-conformance-ec")
	forger := newSeededES256("conformance-ec", "kumi-auth-conformance-forger")
	stranger := newSeededES256("conformance-stranger", "kumi-auth-conformance-stranger")
	jwks, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{ec.toJWK(), ed.toJWK()}})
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
	header := func(extra map[string]any) map[string]any {
		h := map[string]any{"alg": "ES256", "kid": ec.kid, "typ": AccessTokenType}
		for k, v := range extra {
			h[k] = v
		}
		return h
	}
	ok := tokenExpect{TID: testTenant.String(), Subject: "user-1", ClientID: "cli", Scopes: []string{"ledger:transactions:write", "ledger:transactions:read"}}
	unauthenticated := tokenExpect{Code: string(errs.Unauthenticated.Code)}
	pub, err := ec.pub.(*ecdsa.PublicKey).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	cases := []tokenCase{
		{"valid ES256", ec.sign(t, defaultSpec()), ok},
		{"typ in media type form", ec.sign(t, spec(func(s *tokenSpec) { s.typ = "application/at+jwt" })), ok},
		{"audience list containing the expected one", ec.sign(t, spec(func(s *tokenSpec) { s.audience = []string{"other", testAudience} })), ok},
		{"expired inside the leeway", ec.sign(t, spec(func(s *tokenSpec) { s.expiry = at(-10 * time.Second) })), ok},
		{"nbf inside the leeway", ec.sign(t, spec(func(s *tokenSpec) { s.nbf = testNow.Add(10 * time.Second) })), ok},
		{"EdDSA with its key in the JWKS", ed.sign(t, defaultSpec()), unauthenticated},
		{"typ JWT, as an id token", ec.sign(t, spec(func(s *tokenSpec) { s.typ = "JWT" })), unauthenticated},
		{"no typ", ec.sign(t, spec(func(s *tokenSpec) { s.typ = "" })), unauthenticated},
		{"no iat", ec.sign(t, spec(func(s *tokenSpec) { s.noIat = true })), unauthenticated},
		{"crit header", ec.signWithHeader(t, header(map[string]any{"crit": []string{"exp"}})), unauthenticated},
		{"jwk header carrying the attacker key", stranger.signWithHeader(t, header(map[string]any{"jwk": stranger.toJWK()})), unauthenticated},
		{"jku header pointing to the attacker", stranger.signWithHeader(t, header(map[string]any{"jku": "https://evil.example/jwks.json"})), unauthenticated},
		{"x5u header pointing to the attacker", stranger.signWithHeader(t, header(map[string]any{"x5u": "https://evil.example/cert.pem"})), unauthenticated},
		{"forged signature, same kid", forger.sign(t, defaultSpec()), unauthenticated},
		{"unknown kid", stranger.sign(t, defaultSpec()), unauthenticated},
		{"no kid", buildUnsignedToken(t, map[string]any{"alg": "ES256", "typ": AccessTokenType}, "c2lnbmF0dXJl"), unauthenticated},
		{"alg none without signature", buildUnsignedToken(t, map[string]any{"alg": "none", "kid": ec.kid, "typ": AccessTokenType}, ""), unauthenticated},
		{"alg none with fake signature", buildUnsignedToken(t, map[string]any{"alg": "none", "kid": ec.kid, "typ": AccessTokenType}, "unsigned"), unauthenticated},
		{"HS256 signed with the public key", signHS256(t, pub, ec.kid), unauthenticated},
		{"RS256 header", buildUnsignedToken(t, map[string]any{"alg": "RS256", "kid": ec.kid, "typ": AccessTokenType}, "c2lnbmF0dXJl"), unauthenticated},
		{"EdDSA header on the ES256 key", buildUnsignedToken(t, map[string]any{"alg": "EdDSA", "kid": ec.kid, "typ": AccessTokenType}, "c2lnbmF0dXJl"), unauthenticated},
		{"tampered payload", tamperPayload(t, ec.sign(t, defaultSpec())), unauthenticated},
		{"expired past the leeway", ec.sign(t, spec(func(s *tokenSpec) { s.expiry = at(-time.Minute) })), unauthenticated},
		{"nbf past the leeway", ec.sign(t, spec(func(s *tokenSpec) { s.nbf = testNow.Add(time.Minute) })), unauthenticated},
		{"no exp", ec.sign(t, spec(func(s *tokenSpec) { s.noExp = true })), unauthenticated},
		{"wrong audience", ec.sign(t, spec(func(s *tokenSpec) { s.audience = []string{"hashira"} })), unauthenticated},
		{"no audience", ec.sign(t, spec(func(s *tokenSpec) { s.audience = nil })), unauthenticated},
		{"wrong issuer", ec.sign(t, spec(func(s *tokenSpec) { s.issuer = "https://evil.example" })), unauthenticated},
		{"no tid", ec.sign(t, spec(func(s *tokenSpec) { s.tid = "" })), unauthenticated},
		{"tid is not a uuid", ec.sign(t, spec(func(s *tokenSpec) { s.tid = "acme" })), unauthenticated},
		{"nil tid", ec.sign(t, spec(func(s *tokenSpec) { s.tid = "00000000-0000-0000-0000-000000000000" })), unauthenticated},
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
		Revoked:  generateRevocationSuite(t, ec, ok),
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

func generateRevocationSuite(t *testing.T, signer testSigner, ok tokenExpect) revocationSuite {
	t.Helper()
	otherTenant := "01990000-0000-7000-8000-00000000000b"
	thirdTenant := "01990000-0000-7000-8000-00000000000c"
	ago := func(d time.Duration) *time.Time {
		v := testNow.Add(-d)
		return &v
	}
	spec := func(change func(*tokenSpec)) tokenSpec {
		s := defaultSpec()
		s.issuedAt = ago(2 * time.Minute)
		change(&s)
		return s
	}
	expect := func(change func(*tokenExpect)) tokenExpect {
		e := ok
		change(&e)
		return e
	}
	unauthenticated := tokenExpect{Code: string(errs.Unauthenticated.Code)}
	return revocationSuite{
		Comment:  "Each implementation records these kagi.access.revoked entries at the instant `now`, keeps them for `lookback`, and verifies the tokens with the suite JWKS, issuer, audience and leeway.",
		Lookback: "20m",
		Entries: []revocationEntry{
			{TenantID: testTenant.String(), Subject: "user-revoked", NotBefore: *ago(time.Minute)},
			{TenantID: testTenant.String(), ClientID: "cli-revoked", NotBefore: *ago(time.Minute)},
			{TenantID: otherTenant, NotBefore: *ago(time.Minute)},
			{TenantID: testTenant.String(), Subject: "user-old", NotBefore: *ago(30 * time.Minute)},
		},
		Tokens: []tokenCase{
			{"subject revoked after the token was issued", signer.sign(t, spec(func(s *tokenSpec) { s.subject = "user-revoked" })), unauthenticated},
			{"subject revoked without iat", signer.sign(t, spec(func(s *tokenSpec) { s.subject = "user-revoked"; s.noIat = true })), unauthenticated},
			{"subject token issued after not_before", signer.sign(t, spec(func(s *tokenSpec) { s.subject = "user-revoked"; s.issuedAt = ago(30 * time.Second) })), expect(func(e *tokenExpect) { e.Subject = "user-revoked" })},
			{"client revoked after the token was issued", signer.sign(t, spec(func(s *tokenSpec) { s.clientID = "cli-revoked" })), unauthenticated},
			{"another subject and client of the tenant", signer.sign(t, defaultSpec()), ok},
			{"whole tenant revoked", signer.sign(t, spec(func(s *tokenSpec) { s.tid = otherTenant })), unauthenticated},
			{"same subject in another tenant", signer.sign(t, spec(func(s *tokenSpec) { s.tid = thirdTenant; s.subject = "user-revoked" })), expect(func(e *tokenExpect) { e.TID = thirdTenant; e.Subject = "user-revoked" })},
			{"revocation older than the lookback", signer.sign(t, spec(func(s *tokenSpec) { s.subject = "user-old"; s.issuedAt = ago(40 * time.Minute) })), expect(func(e *tokenExpect) { e.Subject = "user-old" })},
		},
	}
}

func (s testSigner) signWithHeader(t *testing.T, header map[string]any) string {
	t.Helper()
	enc := base64.RawURLEncoding
	input := enc.EncodeToString(mustMarshal(t, header)) + "." + enc.EncodeToString(mustMarshal(t, buildClaims(defaultSpec())))
	digest := sha256.Sum256([]byte(input))
	r, sv, err := ecdsa.Sign(rand.Reader, s.key.(*ecdsa.PrivateKey), digest[:])
	if err != nil {
		t.Fatal(err)
	}
	signature := append(r.FillBytes(make([]byte, 32)), sv.FillBytes(make([]byte, 32))...)
	return input + "." + enc.EncodeToString(signature)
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
