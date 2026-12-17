package registry

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

type FeedKind string

const (
	FeedKafka FeedKind = "kafka"
	FeedFile  FeedKind = "file"
)

func (k *FeedKind) UnmarshalText(b []byte) error {
	switch kind := FeedKind(b); kind {
	case "", FeedKafka, FeedFile:
		*k = kind
		return nil
	default:
		return fmt.Errorf("registry: invalid TENANCY_FEED %q, expected kafka or file", b)
	}
}

type Config struct {
	Feed        FeedKind      `env:"TENANCY_FEED"`
	Product     string        `env:"TENANCY_PRODUCT"`
	Topic       string        `env:"TENANCY_FEED_TOPIC" envDefault:"kanri.tenant.v1"`
	Brokers     []string      `env:"TENANCY_FEED_BROKERS" envSeparator:","`
	File        string        `env:"TENANCY_FEED_FILE" envDefault:"/etc/kumi/tenancy/tenants.json"`
	ReloadEvery time.Duration `env:"TENANCY_FEED_RELOAD_EVERY" envDefault:"60s"`
	StaleAfter  time.Duration `env:"TENANCY_FEED_STALE_AFTER" envDefault:"90s"`
}

// Enabled is false only while products move off the old resolvers (ADR 13 section 8).
func (c Config) Enabled() bool { return c.Feed != "" }

// Feed fills the registry; it is an app component with a readiness check.
type Feed interface {
	Name() string
	Run(ctx context.Context) error
	Ready(ctx context.Context) error
}

// NewFeed builds the configured feed. fallbackBrokers are the product's own brokers, used when TENANCY_FEED_BROKERS
// is not set.
func NewFeed(cfg Config, registry *Registry, fallbackBrokers []string, logger *slog.Logger) (Feed, error) {
	switch cfg.Feed {
	case FeedKafka:
		brokers := cfg.Brokers
		if len(brokers) == 0 {
			brokers = fallbackBrokers
		}
		if len(brokers) == 0 {
			return nil, fmt.Errorf("registry: TENANCY_FEED=kafka needs TENANCY_FEED_BROKERS or KAFKA_BROKERS")
		}
		return NewKafkaFeed(KafkaConfig{Brokers: brokers, Topic: cfg.Topic, StaleAfter: cfg.StaleAfter, Logger: logger}, registry)
	case FeedFile:
		return NewFileFeed(FileConfig{Path: cfg.File, ReloadEvery: cfg.ReloadEvery, StaleAfter: cfg.StaleAfter, Logger: logger}, registry)
	default:
		return nil, fmt.Errorf("registry: TENANCY_FEED is not set")
	}
}
