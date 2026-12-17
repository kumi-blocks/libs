package auth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"go.yaml.in/yaml/v3"
)

const externalConformanceFile = "external-tokens.yaml"

type externalSuite struct {
	Comment string            `yaml:"comment"`
	Now     time.Time         `yaml:"now"`
	Issuer  string            `yaml:"issuer"`
	Leeway  string            `yaml:"leeway"`
	JWKS    string            `yaml:"jwks"`
	Configs []externalProfile `yaml:"configs"`
}

type externalProfile struct {
	Name          string      `yaml:"name"`
	Audience      string      `yaml:"audience"`
	TenantClaim   string      `yaml:"tenant_claim,omitempty"`
	ScopeClaims   []string    `yaml:"scope_claims,omitempty,flow"`
	ScopePrefix   string      `yaml:"scope_prefix,omitempty"`
	SingleTenant  string      `yaml:"single_tenant,omitempty"`
	SharedTenancy bool        `yaml:"shared_tenancy,omitempty"`
	Tokens        []tokenCase `yaml:"tokens"`
}

func TestConformanceExternalTokens(t *testing.T) {
	path := filepath.Join("..", "..", "conformance", externalConformanceFile)
	if *updateConformance {
		writeYAML(t, path, generateExternalSuite(t))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var suite externalSuite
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
	if len(suite.Configs) == 0 {
		t.Fatal("empty suite")
	}
	for _, cfg := range suite.Configs {
		t.Run(cfg.Name, func(t *testing.T) {
			opts := []VerifierOption{WithVerifierClock(clock.NewFake(suite.Now)), WithExternalIssuer(cfg.TenantClaim, cfg.ScopeClaims, cfg.ScopePrefix)}
			if cfg.SingleTenant != "" {
				opts = append(opts, WithSingleTenant(parseTestID(cfg.SingleTenant)))
			}
			if cfg.SharedTenancy {
				opts = append(opts, WithExternalSharedTenancy())
			}
			v, err := NewVerifier(NewStaticKeySet(keys.Keys...), suite.Issuer, cfg.Audience, leeway, opts...)
			if err != nil {
				t.Fatal(err)
			}
			runTokenCases(t, v, cfg.Tokens)
		})
	}
}

func generateExternalSuite(t *testing.T) externalSuite {
	t.Helper()
	rs := newRSASigner(t, "kc-rs256", jose.RS256, 2048)
	ps := newRSASigner(t, "kc-ps256", jose.PS256, 2048)
	ec := newSeededES256("kc-es256", "kumi-auth-external-ec")
	forger := newRSASigner(t, "kc-rs256", jose.RS256, 2048)
	jwks, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{rs.toJWK(), ps.toJWK(), ec.toJWK()}})
	if err != nil {
		t.Fatal(err)
	}
	spec := func(change func(*tokenSpec)) tokenSpec { return externalSpec(change) }
	scopes := []string{"ledger:transactions:write", "ledger:transactions:read"}
	assigned := tokenExpect{TID: testTenant.String(), Subject: "user-1", ClientID: "cli", Scopes: scopes}
	unauthenticated := tokenExpect{Code: string(errs.Unauthenticated.Code)}
	single := externalProfile{
		Name:         "single tenant, tenant claim kumi_tid",
		Audience:     testAudience,
		TenantClaim:  "kumi_tid",
		SingleTenant: testTenant.String(),
		Tokens: []tokenCase{
			{"RS256 without tenant claim gets the configured tenant", rs.sign(t, spec(nil)), assigned},
			{"PS256 without tenant claim", ps.sign(t, spec(nil)), assigned},
			{"ES256 with an opaque kid", ec.sign(t, spec(nil)), assigned},
			{"tenant claim equal to the configured tenant", rs.sign(t, spec(func(s *tokenSpec) { s.extra = map[string]any{"kumi_tid": testTenant.String()} })), assigned},
			{"another tid claim is ignored", rs.sign(t, spec(func(s *tokenSpec) { s.tid = "entra-directory" })), assigned},
			{"client id from azp", rs.sign(t, spec(func(s *tokenSpec) {
				s.drop = []string{"client_id"}
				s.extra = map[string]any{"azp": "kc-client"}
			})), tokenExpect{TID: testTenant.String(), Subject: "user-1", ClientID: "kc-client", Scopes: scopes}},
			{"tenant claim of another tenant", rs.sign(t, spec(func(s *tokenSpec) { s.extra = map[string]any{"kumi_tid": otherTenant.String()} })), unauthenticated},
			{"tenant claim is not a uuid", rs.sign(t, spec(func(s *tokenSpec) { s.extra = map[string]any{"kumi_tid": "acme"} })), unauthenticated},
			{"forged signature, same kid", forger.sign(t, spec(nil)), unauthenticated},
			{"wrong issuer", rs.sign(t, spec(func(s *tokenSpec) { s.issuer = "https://other-realm.test" })), unauthenticated},
			{"wrong audience", rs.sign(t, spec(func(s *tokenSpec) { s.audience = []string{"account"} })), unauthenticated},
			{"no exp", rs.sign(t, spec(func(s *tokenSpec) { s.noExp = true })), unauthenticated},
			{"alg none", buildUnsignedToken(t, map[string]any{"alg": "none", "kid": rs.kid}, ""), unauthenticated},
		},
	}
	entra := externalProfile{
		Name:         "app roles and scp",
		Audience:     testAudience,
		ScopeClaims:  []string{"scp", "roles"},
		SingleTenant: testTenant.String(),
		Tokens: []tokenCase{
			{"union of scp and roles, no duplicates", rs.sign(t, spec(func(s *tokenSpec) {
				s.drop = []string{"scope"}
				s.extra = map[string]any{"scp": "ledger:ledgers:read", "roles": []any{"ledger:accounts:read", "ledger:ledgers:read"}}
			})), tokenExpect{TID: testTenant.String(), Subject: "user-1", ClientID: "cli", Scopes: []string{"ledger:ledgers:read", "ledger:accounts:read"}}},
			{"scope claim not configured is ignored", rs.sign(t, spec(nil)), tokenExpect{TID: testTenant.String(), Subject: "user-1", ClientID: "cli"}},
			{"role that is not a string", rs.sign(t, spec(func(s *tokenSpec) { s.extra = map[string]any{"roles": []any{"ledger:accounts:read", 3}} })), unauthenticated},
		},
	}
	cognito := externalProfile{
		Name:         "scope prefix in place of the audience",
		ScopePrefix:  "kura/",
		SingleTenant: testTenant.String(),
		Tokens: []tokenCase{
			{"only prefixed scopes, prefix removed", rs.sign(t, spec(func(s *tokenSpec) {
				s.drop = []string{"aud"}
				s.scope = "kura/ledger:accounts:read other/ledger:accounts:write ledger:holds:read kura/"
			})), tokenExpect{TID: testTenant.String(), Subject: "user-1", ClientID: "cli", Scopes: []string{"ledger:accounts:read"}}},
		},
	}
	shared := externalProfile{
		Name:          "shared tenancy opt-in",
		Audience:      testAudience,
		SharedTenancy: true,
		Tokens: []tokenCase{
			{"tenant from the tid claim", rs.sign(t, spec(func(s *tokenSpec) { s.tid = otherTenant.String() })), tokenExpect{TID: otherTenant.String(), Subject: "user-1", ClientID: "cli", Scopes: scopes}},
			{"no tenant claim", rs.sign(t, spec(nil)), unauthenticated},
		},
	}
	return externalSuite{
		Comment: "Generated by `go test ./auth -run TestConformanceExternalTokens -update` in libs/kumi-auth/go. Every implementation builds, for each config, a verifier with AUTH_PROFILE=external and those settings, verifies each token with this JWKS, issuer and leeway at the instant `now`, then checks the result.",
		Now:     testNow,
		Issuer:  testIssuer,
		Leeway:  testLeeway.String(),
		JWKS:    string(jwks),
		Configs: []externalProfile{single, entra, cognito, shared},
	}
}

func writeYAML(t *testing.T, path string, value any) {
	t.Helper()
	var b strings.Builder
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(value); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}
