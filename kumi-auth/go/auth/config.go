package auth

import (
	"errors"
	"time"
)

type Config struct {
	JWKSURL               string        `env:"AUTH_JWKS_URL"`
	Issuer                string        `env:"AUTH_ISSUER"`
	Audience              string        `env:"AUTH_AUDIENCE"`
	Leeway                time.Duration `env:"AUTH_LEEWAY" envDefault:"30s"`
	JWKSRefreshEvery      time.Duration `env:"AUTH_JWKS_REFRESH_EVERY" envDefault:"10m"`
	JWKSMinRefreshWait    time.Duration `env:"AUTH_JWKS_MIN_REFRESH_WAIT" envDefault:"30s"`
	Profile               Profile       `env:"AUTH_PROFILE" envDefault:"kumi"`
	TenantClaim           string        `env:"AUTH_TENANT_CLAIM"`
	ScopeClaims           []string      `env:"AUTH_SCOPE_CLAIMS"`
	ScopePrefix           string        `env:"AUTH_SCOPE_PREFIX"`
	ExternalSharedTenancy bool          `env:"AUTH_EXTERNAL_SHARED_TENANCY"`
}

const maxLeeway = 5 * time.Minute

func (c Config) Validate() error {
	var problems []error
	if c.JWKSURL == "" {
		problems = append(problems, errors.New("AUTH_JWKS_URL is required"))
	}
	if c.Issuer == "" {
		problems = append(problems, errors.New("AUTH_ISSUER is required"))
	}
	if c.Leeway < 0 || c.Leeway > maxLeeway {
		problems = append(problems, errors.New("AUTH_LEEWAY must be between 0 and 5m"))
	}
	profile, err := ParseProfile(string(c.Profile))
	if err != nil {
		problems = append(problems, err)
	}
	if profile == ProfileExternal {
		problems = append(problems, c.validateExternal()...)
	} else {
		problems = append(problems, c.validateKumi()...)
	}
	return errors.Join(problems...)
}

func (c Config) validateKumi() []error {
	var problems []error
	if c.Audience == "" {
		problems = append(problems, errors.New("AUTH_AUDIENCE is required"))
	}
	externalOnly := []struct {
		name string
		set  bool
	}{
		{"AUTH_TENANT_CLAIM", c.TenantClaim != ""},
		{"AUTH_SCOPE_CLAIMS", len(c.ScopeClaims) > 0},
		{"AUTH_SCOPE_PREFIX", c.ScopePrefix != ""},
		{"AUTH_EXTERNAL_SHARED_TENANCY", c.ExternalSharedTenancy},
	}
	for _, setting := range externalOnly {
		if setting.set {
			problems = append(problems, errors.New(setting.name+" is only valid with AUTH_PROFILE=external"))
		}
	}
	return problems
}

func (c Config) validateExternal() []error {
	if c.Audience == "" && c.ScopePrefix == "" {
		return []error{errors.New("AUTH_AUDIENCE is required unless AUTH_SCOPE_PREFIX names the API, as with Cognito")}
	}
	return nil
}

// BuildVerifierOptions turns the external profile settings into verifier options. A block in single tenancy adds
// WithSingleTenant with its TENANCY_TENANT_ID.
func (c Config) BuildVerifierOptions() []VerifierOption {
	if c.Profile != ProfileExternal {
		return nil
	}
	opts := []VerifierOption{WithExternalIssuer(c.TenantClaim, c.ScopeClaims, c.ScopePrefix)}
	if c.ExternalSharedTenancy {
		opts = append(opts, WithExternalSharedTenancy())
	}
	return opts
}
