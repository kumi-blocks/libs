package auth

import (
	"strings"
	"testing"
	"time"
)

func validKumiConfig() Config {
	return Config{JWKSURL: "https://issuer.test/jwks", Issuer: testIssuer, Audience: testAudience, Leeway: 30 * time.Second}
}

func TestConfigValidateProfiles(t *testing.T) {
	cases := map[string]struct {
		change  func(*Config)
		problem string
	}{
		"kumi default":                {func(*Config) {}, ""},
		"kumi without audience":       {func(c *Config) { c.Audience = "" }, "AUTH_AUDIENCE is required"},
		"tenant claim in kumi":        {func(c *Config) { c.TenantClaim = "kumi_tid" }, "AUTH_TENANT_CLAIM is only valid with AUTH_PROFILE=external"},
		"scope claims in kumi":        {func(c *Config) { c.ScopeClaims = []string{"roles"} }, "AUTH_SCOPE_CLAIMS is only valid"},
		"scope prefix in kumi":        {func(c *Config) { c.ScopePrefix = "kura/" }, "AUTH_SCOPE_PREFIX is only valid"},
		"shared tenancy in kumi":      {func(c *Config) { c.ExternalSharedTenancy = true }, "AUTH_EXTERNAL_SHARED_TENANCY is only valid"},
		"unknown profile":             {func(c *Config) { c.Profile = "okta" }, "invalid AUTH_PROFILE"},
		"external with audience":      {func(c *Config) { c.Profile = ProfileExternal; c.ScopeClaims = []string{"roles"} }, ""},
		"external cognito":            {func(c *Config) { c.Profile = ProfileExternal; c.Audience = ""; c.ScopePrefix = "kura/" }, ""},
		"external without audience":   {func(c *Config) { c.Profile = ProfileExternal; c.Audience = "" }, "unless AUTH_SCOPE_PREFIX"},
		"leeway too large":            {func(c *Config) { c.Leeway = time.Hour }, "AUTH_LEEWAY"},
		"no jwks url and no issuer":   {func(c *Config) { c.JWKSURL = ""; c.Issuer = "" }, "AUTH_JWKS_URL is required"},
		"external with shared opt-in": {func(c *Config) { c.Profile = ProfileExternal; c.ExternalSharedTenancy = true }, ""},
	}
	for name, tc := range cases {
		cfg := validKumiConfig()
		tc.change(&cfg)
		err := cfg.Validate()
		switch {
		case tc.problem == "" && err != nil:
			t.Errorf("%s: unexpected %v", name, err)
		case tc.problem != "" && (err == nil || !strings.Contains(err.Error(), tc.problem)):
			t.Errorf("%s: want %q, got %v", name, tc.problem, err)
		}
	}
}

func TestConfigBuildVerifierOptions(t *testing.T) {
	keys := NewStaticKeySet()
	kumi := validKumiConfig()
	if opts := kumi.BuildVerifierOptions(); opts != nil {
		t.Fatalf("kumi profile options = %d", len(opts))
	}
	external := validKumiConfig()
	external.Profile = ProfileExternal
	external.TenantClaim = "kumi_tid"
	external.ScopeClaims = []string{"roles"}
	v, err := NewVerifier(keys, testIssuer, testAudience, testLeeway, append(external.BuildVerifierOptions(), WithSingleTenant(testTenant))...)
	if err != nil {
		t.Fatal(err)
	}
	if v.profile != ProfileExternal || v.tenantClaim != "kumi_tid" || v.scopeClaims[0] != "roles" || v.singleTenant != testTenant {
		t.Fatalf("verifier = %+v", v)
	}
	external.ExternalSharedTenancy = true
	if _, err := NewVerifier(keys, testIssuer, testAudience, testLeeway, external.BuildVerifierOptions()...); err != nil {
		t.Fatalf("shared opt-in: %v", err)
	}
	external.ExternalSharedTenancy = false
	if _, err := NewVerifierFromConfig(external); err == nil {
		t.Fatal("external without a tenancy choice must fail")
	}
}

func TestParseProfile(t *testing.T) {
	var p Profile
	if err := p.UnmarshalText([]byte("external")); err != nil || p != ProfileExternal {
		t.Fatalf("external: %q %v", p, err)
	}
	if err := p.UnmarshalText([]byte("")); err != nil || p != ProfileKumi {
		t.Fatalf("empty: %q %v", p, err)
	}
	if err := p.UnmarshalText([]byte("Kumi")); err == nil {
		t.Fatal("profile is case sensitive")
	}
}
