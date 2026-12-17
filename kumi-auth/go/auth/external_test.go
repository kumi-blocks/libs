package auth

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/go-jose/go-jose/v4"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

var otherTenant = parseTestID("01990000-0000-7000-8000-00000000000b")

func newExternalVerifier(t *testing.T, keys KeySet, audience string, opts ...VerifierOption) *Verifier {
	t.Helper()
	opts = append([]VerifierOption{WithVerifierClock(clock.NewFake(testNow))}, opts...)
	v, err := NewVerifier(keys, testIssuer, audience, testLeeway, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func externalSpec(change func(*tokenSpec)) tokenSpec {
	s := defaultSpec()
	s.tid = ""
	if change != nil {
		change(&s)
	}
	return s
}

func TestExternalSingleTenantAssignsTokensWithoutTenant(t *testing.T) {
	signers := []testSigner{
		newRSASigner(t, "opaque-rs", jose.RS256, 2048),
		newRSASigner(t, "opaque-ps", jose.PS256, 3072),
		newES256Signer(t, "opaque-es256"),
		newES384Signer(t, "opaque-es384"),
		newEd25519Signer(t, "opaque-ed"),
	}
	v := newExternalVerifier(t, NewStaticKeySet(toJWKs(signers)...), testAudience,
		WithExternalIssuer("", nil, ""), WithSingleTenant(testTenant))
	for _, s := range signers {
		claims, err := v.Verify(context.Background(), s.sign(t, externalSpec(nil)))
		if err != nil {
			t.Fatalf("%s: %v", s.alg, err)
		}
		if claims.TenantID != testTenant || claims.ClientID != "cli" {
			t.Fatalf("%s: claims = %+v", s.alg, claims)
		}
		if !slices.Equal(claims.Scopes, []string{"ledger:transactions:write", "ledger:transactions:read"}) {
			t.Fatalf("%s: scopes = %v", s.alg, claims.Scopes)
		}
	}
}

func TestExternalSingleTenantChecksTheTenantClaim(t *testing.T) {
	signer := newRSASigner(t, "kc-key", jose.RS256, 2048)
	v := newExternalVerifier(t, NewStaticKeySet(signer.toJWK()), testAudience,
		WithExternalIssuer("kumi_tid", nil, ""), WithSingleTenant(testTenant))
	same := signer.sign(t, externalSpec(func(s *tokenSpec) {
		s.extra = map[string]any{"kumi_tid": testTenant.String(), "tid": "entra-directory-id"}
	}))
	if claims, err := v.Verify(context.Background(), same); err != nil || claims.TenantID != testTenant {
		t.Fatalf("same tenant: %+v %v", claims, err)
	}
	rejected := map[string]map[string]any{
		"another tenant":    {"kumi_tid": otherTenant.String()},
		"not a uuid":        {"kumi_tid": "acme"},
		"not a string":      {"kumi_tid": 42},
		"nil uuid":          {"kumi_tid": "00000000-0000-0000-0000-000000000000"},
		"scope not a list":  {"scope": 7},
		"client not string": {"client_id": 7},
	}
	for name, extra := range rejected {
		raw := signer.sign(t, externalSpec(func(s *tokenSpec) { s.extra = extra }))
		if _, err := v.Verify(context.Background(), raw); !errs.HasCode(err, errs.Unauthenticated) {
			t.Errorf("%s: want KUMI-0002, got %v", name, err)
		}
	}
}

func TestExternalSharedTenancyNeedsTheTenantClaim(t *testing.T) {
	signer := newRSASigner(t, "kc-key", jose.RS256, 2048)
	v := newExternalVerifier(t, NewStaticKeySet(signer.toJWK()), testAudience,
		WithExternalIssuer("", nil, ""), WithExternalSharedTenancy())
	claims, err := v.Verify(context.Background(), signer.sign(t, externalSpec(func(s *tokenSpec) { s.tid = otherTenant.String() })))
	if err != nil || claims.TenantID != otherTenant {
		t.Fatalf("tenant claim: %+v %v", claims, err)
	}
	if _, err := v.Verify(context.Background(), signer.sign(t, externalSpec(nil))); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("no tenant claim: want KUMI-0002, got %v", err)
	}
}

func TestExternalReadsScopesFromClaimsAndPrefix(t *testing.T) {
	signer := newRSASigner(t, "key", jose.RS256, 2048)
	keys := NewStaticKeySet(signer.toJWK())
	entra := newExternalVerifier(t, keys, testAudience,
		WithExternalIssuer("", []string{"scp", "roles"}, ""), WithSingleTenant(testTenant))
	raw := signer.sign(t, externalSpec(func(s *tokenSpec) {
		s.drop = []string{"scope", "client_id"}
		s.extra = map[string]any{"scp": "ledger:ledgers:read", "roles": []any{"ledger:accounts:read", "ledger:ledgers:read"}, "azp": "entra-app"}
	}))
	claims, err := entra.Verify(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(claims.Scopes, []string{"ledger:ledgers:read", "ledger:accounts:read"}) || claims.ClientID != "entra-app" {
		t.Fatalf("claims = %+v", claims)
	}
	if _, err = entra.Verify(context.Background(), signer.sign(t, externalSpec(func(s *tokenSpec) {
		s.extra = map[string]any{"roles": []any{"ledger:accounts:read", 3}}
	}))); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("non-string role: want KUMI-0002, got %v", err)
	}

	cognito := newExternalVerifier(t, keys, "",
		WithExternalIssuer("", nil, "kura/"), WithSingleTenant(testTenant))
	raw = signer.sign(t, externalSpec(func(s *tokenSpec) {
		s.drop = []string{"aud", "client_id"}
		s.scope = "kura/ledger:accounts:read other-api/ledger:accounts:write kura/ ledger:holds:read"
		s.extra = map[string]any{"client_id": "cognito-client"}
	}))
	claims, err = cognito.Verify(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(claims.Scopes, []string{"ledger:accounts:read"}) || claims.ClientID != "cognito-client" {
		t.Fatalf("claims = %+v", claims)
	}
}

func TestExternalRejectsWeakOrUnboundTokens(t *testing.T) {
	signer := newRSASigner(t, "key", jose.RS256, 2048)
	stranger := newRSASigner(t, "key", jose.RS256, 2048)
	v := newExternalVerifier(t, NewStaticKeySet(signer.toJWK()), testAudience,
		WithExternalIssuer("", nil, ""), WithSingleTenant(testTenant))
	cases := map[string]string{
		"other key, same kid": stranger.sign(t, externalSpec(nil)),
		"wrong issuer":        signer.sign(t, externalSpec(func(s *tokenSpec) { s.issuer = "https://other-realm.test" })),
		"wrong audience":      signer.sign(t, externalSpec(func(s *tokenSpec) { s.audience = []string{"account"} })),
		"no exp":              signer.sign(t, externalSpec(func(s *tokenSpec) { s.noExp = true })),
		"hs256 with pub key":  signHS256(t, []byte("a-shared-secret-of-thirty-two-by"), "key"),
		"alg none":            buildUnsignedToken(t, map[string]any{"alg": "none", "kid": "key"}, ""),
	}
	for name, raw := range cases {
		if _, err := v.Verify(context.Background(), raw); !errs.HasCode(err, errs.Unauthenticated) {
			t.Errorf("%s: want KUMI-0002, got %v", name, err)
		}
	}
}

func TestKeySetRejectsRSAUnder2048Bits(t *testing.T) {
	weak := newRSASigner(t, "weak", jose.RS256, 1024)
	if _, err := NewStaticKeySet(weak.toJWK()).FindKey(context.Background(), "weak", jose.RS256); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("want ErrUnknownKey, got %v", err)
	}
}

func TestKumiProfileStaysStrict(t *testing.T) {
	rs := newRSASigner(t, testKeyID(1), jose.RS256, 2048)
	ed := newEd25519Signer(t, "opaque")
	v := newExternalVerifier(t, NewStaticKeySet(rs.toJWK(), ed.toJWK()), testAudience, WithSingleTenant(testTenant))
	cases := map[string]string{
		"rs256 in kumi profile":     rs.sign(t, defaultSpec()),
		"opaque kid":                ed.sign(t, defaultSpec()),
		"no tid with single tenant": ed.sign(t, externalSpec(nil)),
		"scope as a list":           ed.sign(t, externalSpec(func(s *tokenSpec) { s.extra = map[string]any{"scope": []any{"a:b"}} })),
	}
	for name, raw := range cases {
		if _, err := v.Verify(context.Background(), raw); !errs.HasCode(err, errs.Unauthenticated) {
			t.Errorf("%s: want KUMI-0002, got %v", name, err)
		}
	}
	signer := newEd25519Signer(t, testKeyID(1))
	strict := newExternalVerifier(t, NewStaticKeySet(signer.toJWK()), testAudience, WithSingleTenant(otherTenant))
	if claims, err := strict.Verify(context.Background(), signer.sign(t, defaultSpec())); err != nil || claims.TenantID != testTenant {
		t.Fatalf("kumi token with a single tenant option: %+v %v", claims, err)
	}
}

func TestNewVerifierValidatesTheProfile(t *testing.T) {
	keys := NewStaticKeySet()
	cases := map[string]struct {
		audience string
		opts     []VerifierOption
		problem  string
	}{
		"external without tenancy choice": {testAudience, []VerifierOption{WithExternalIssuer("", nil, "")}, "TENANCY_MODE=single"},
		"external without audience":       {"", []VerifierOption{WithExternalIssuer("", nil, ""), WithSingleTenant(testTenant)}, "audience"},
		"kumi without audience":           {"", nil, "audience"},
		"shared tenancy in kumi":          {testAudience, []VerifierOption{WithExternalSharedTenancy()}, "external profile"},
		"single and shared":               {testAudience, []VerifierOption{WithExternalIssuer("", nil, ""), WithSingleTenant(testTenant), WithExternalSharedTenancy()}, "exclude"},
	}
	for name, tc := range cases {
		_, err := NewVerifier(keys, testIssuer, tc.audience, testLeeway, tc.opts...)
		if err == nil || !strings.Contains(err.Error(), tc.problem) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, err := NewVerifier(keys, testIssuer, "", testLeeway, WithExternalIssuer("", nil, "kura/"), WithSingleTenant(ids.UUID{})); err == nil {
		t.Error("external with a nil single tenant must need a tenancy choice")
	}
}
