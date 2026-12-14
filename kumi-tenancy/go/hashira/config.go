package hashira

import (
	"errors"
	"time"
)

const (
	DefaultTopic    = "hashira.tenant.v1"
	DefaultAudience = "hashira"
	DefaultScope    = "hashira:placement:read"
)

type Config struct {
	URL              string        `env:"TENANCY_HASHIRA_URL"`
	Block            string        `env:"TENANCY_HASHIRA_BLOCK"`
	Timeout          time.Duration `env:"TENANCY_HASHIRA_TIMEOUT" envDefault:"2s"`
	DefaultTTL       time.Duration `env:"TENANCY_HASHIRA_DEFAULT_TTL" envDefault:"60s"`
	NegativeTTL      time.Duration `env:"TENANCY_HASHIRA_NEGATIVE_TTL" envDefault:"5s"`
	FailureThreshold int           `env:"TENANCY_HASHIRA_FAILURE_THRESHOLD" envDefault:"5"`
	OpenFor          time.Duration `env:"TENANCY_HASHIRA_OPEN_FOR" envDefault:"10s"`
	Topic            string        `env:"TENANCY_HASHIRA_TOPIC" envDefault:"hashira.tenant.v1"`
	Token            TokenConfig
}

type TokenConfig struct {
	URL          string `env:"TENANCY_HASHIRA_TOKEN_URL"`
	ClientID     string `env:"TENANCY_HASHIRA_CLIENT_ID"`
	ClientSecret string `env:"TENANCY_HASHIRA_CLIENT_SECRET"`
	Audience     string `env:"TENANCY_HASHIRA_AUDIENCE" envDefault:"hashira"`
	Scope        string `env:"TENANCY_HASHIRA_SCOPE" envDefault:"hashira:placement:read"`
}

func (c Config) validate() error {
	if c.URL == "" || c.Block == "" {
		return errors.New("hashira: TENANCY_HASHIRA_URL and TENANCY_HASHIRA_BLOCK are required")
	}
	if c.Timeout <= 0 || c.DefaultTTL < 0 || c.NegativeTTL < 0 || c.OpenFor <= 0 || c.FailureThreshold <= 0 {
		return errors.New("hashira: timeout, open-for and failure threshold must be positive, TTLs not negative")
	}
	return nil
}

func (c *Config) applyDefaults() {
	if c.Timeout == 0 {
		c.Timeout = 2 * time.Second
	}
	if c.DefaultTTL == 0 {
		c.DefaultTTL = time.Minute
	}
	if c.NegativeTTL == 0 {
		c.NegativeTTL = 5 * time.Second
	}
	if c.FailureThreshold == 0 {
		c.FailureThreshold = 5
	}
	if c.OpenFor == 0 {
		c.OpenFor = 10 * time.Second
	}
	if c.Topic == "" {
		c.Topic = DefaultTopic
	}
}
