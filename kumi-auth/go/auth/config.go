package auth

import (
	"errors"
	"time"
)

type Config struct {
	JWKSURL            string        `env:"AUTH_JWKS_URL"`
	Issuer             string        `env:"AUTH_ISSUER"`
	Audience           string        `env:"AUTH_AUDIENCE"`
	Leeway             time.Duration `env:"AUTH_LEEWAY" envDefault:"30s"`
	JWKSRefreshEvery   time.Duration `env:"AUTH_JWKS_REFRESH_EVERY" envDefault:"10m"`
	JWKSMinRefreshWait time.Duration `env:"AUTH_JWKS_MIN_REFRESH_WAIT" envDefault:"30s"`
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
	return errors.Join(problems...)
}
