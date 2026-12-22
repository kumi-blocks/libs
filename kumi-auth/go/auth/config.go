package auth

import (
	"errors"
	"fmt"
	"time"
)

type Config struct {
	JWKSURL            string        `env:"AUTH_JWKS_URL"`
	Issuer             string        `env:"AUTH_ISSUER"`
	Audience           string        `env:"AUTH_AUDIENCE"`
	Leeway             time.Duration `env:"AUTH_LEEWAY" envDefault:"30s"`
	JWKSRefreshEvery   time.Duration `env:"AUTH_JWKS_REFRESH_EVERY" envDefault:"10m"`
	JWKSMinRefreshWait time.Duration `env:"AUTH_JWKS_MIN_REFRESH_WAIT" envDefault:"30s"`
	DPoPOrigins        []string      `env:"AUTH_DPOP_ORIGINS" envSeparator:","`
	DPoPWindow         time.Duration `env:"AUTH_DPOP_WINDOW" envDefault:"60s"`
	// TrustedProxies are the CIDRs or addresses past which X-Forwarded-For names the caller.
	TrustedProxies []string `env:"AUTH_TRUSTED_PROXIES" envSeparator:","`
	// Installation is required only by a contract with scopes on customers (ADR 42).
	Installation Installation `env:"KUMI_INSTALLATION"`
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
	if c.Audience == "" {
		problems = append(problems, errors.New("AUTH_AUDIENCE is required"))
	}
	if c.Leeway < 0 || c.Leeway > maxLeeway {
		problems = append(problems, errors.New("AUTH_LEEWAY must be between 0 and 5m"))
	}
	if c.DPoPWindow < 0 || c.DPoPWindow > maxProofWindow {
		problems = append(problems, errors.New("AUTH_DPOP_WINDOW must be between 0 and 5m"))
	}
	if _, err := ParseTrustedProxies(c.TrustedProxies); err != nil {
		problems = append(problems, fmt.Errorf("AUTH_TRUSTED_PROXIES: %w", err))
	}
	return errors.Join(problems...)
}

// ReadProofConfig answers the DPoP settings, for NewProofVerifier and WithProofVerifier.
func (c Config) ReadProofConfig() ProofConfig {
	return ProofConfig{Origins: c.DPoPOrigins, Window: c.DPoPWindow}
}
