package ratelimit

import (
	"crypto/tls"
	"errors"
	"fmt"
	"time"
)

type Backend string

const (
	BackendMemory Backend = "memory"
	BackendValkey Backend = "valkey"
)

type Config struct {
	Backend        Backend       `env:"RATELIMIT_BACKEND" envDefault:"memory"`
	Product        string        `env:"RATELIMIT_PRODUCT"`
	DefaultPlan    string        `env:"RATELIMIT_DEFAULT_PLAN" envDefault:"default"`
	DefaultRPS     int64         `env:"RATELIMIT_DEFAULT_RPS"`
	DefaultBurst   int64         `env:"RATELIMIT_DEFAULT_BURST"`
	MaxEntries     int           `env:"RATELIMIT_MAX_ENTRIES" envDefault:"100000"`
	ValkeyAddrs    []string      `env:"RATELIMIT_VALKEY_ADDRS"`
	ValkeyUsername string        `env:"RATELIMIT_VALKEY_USERNAME"`
	ValkeyPassword string        `env:"RATELIMIT_VALKEY_PASSWORD"`
	ValkeyTLS      bool          `env:"RATELIMIT_VALKEY_TLS"`
	ValkeyTimeout  time.Duration `env:"RATELIMIT_VALKEY_TIMEOUT" envDefault:"50ms"`
}

func ParseBackend(s string) (Backend, error) {
	switch b := Backend(s); b {
	case BackendMemory, BackendValkey:
		return b, nil
	default:
		return "", fmt.Errorf("ratelimit: invalid RATELIMIT_BACKEND %q, expected memory or valkey", s)
	}
}

func (b *Backend) UnmarshalText(text []byte) error {
	parsed, err := ParseBackend(string(text))
	if err != nil {
		return err
	}
	*b = parsed
	return nil
}

func (c Config) Validate() error {
	var problems []error
	if _, err := ParseBackend(string(c.Backend)); err != nil {
		problems = append(problems, err)
	}
	if c.Product == "" {
		problems = append(problems, errors.New("RATELIMIT_PRODUCT is required"))
	}
	if c.DefaultRPS < 0 || c.DefaultBurst < 0 {
		problems = append(problems, errors.New("RATELIMIT_DEFAULT_RPS and RATELIMIT_DEFAULT_BURST must not be negative"))
	}
	if c.Backend == BackendValkey && len(c.ValkeyAddrs) == 0 {
		problems = append(problems, errors.New("RATELIMIT_VALKEY_ADDRS is required with RATELIMIT_BACKEND=valkey"))
	}
	return errors.Join(problems...)
}

func (c Config) DefaultPolicy() Policy {
	return Policy{Plan: c.DefaultPlan, RequestsPerSecond: c.DefaultRPS, Burst: c.DefaultBurst}
}

func NewLimiterFromConfig(cfg Config) (IRateLimiter, func(), error) {
	if err := cfg.Validate(); err != nil {
		return nil, nil, err
	}
	if cfg.Backend == BackendMemory {
		return NewMemoryLimiter(cfg.MaxEntries), func() {}, nil
	}
	valkeyCfg := ValkeyConfig{
		Addresses: cfg.ValkeyAddrs,
		Username:  cfg.ValkeyUsername,
		Password:  cfg.ValkeyPassword,
		Timeout:   cfg.ValkeyTimeout,
	}
	if cfg.ValkeyTLS {
		valkeyCfg.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	limiter, err := NewValkeyLimiter(valkeyCfg)
	if err != nil {
		return nil, nil, err
	}
	return NewDenialWindow(limiter, cfg.MaxEntries, nil), limiter.Close, nil
}
