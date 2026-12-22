// Package guard assembles what a service needs to check an access token, so that none of it is left out: the keys, the
// revocations, the key rotations, the DPoP origins and the trusted proxies (ADR 03, ADR 16).
package guard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-auth/go/revocation"
	"github.com/kumi-blocks/libs/kumi-auth/go/rotation"
)

const name = "access-guard"

type Config struct {
	Auth       auth.Config
	Revocation revocation.Config
	// Brokers are the service's own, used when Revocation names none.
	Brokers []string
}

type KeySet interface {
	auth.KeySet
	rotation.Refresher
}

type options struct {
	keys KeySet
}

type Option func(*options)

// WithKeySet takes the keys from the service instead of AUTH_JWKS_URL, as the issuer itself does.
func WithKeySet(keys KeySet) Option {
	return func(o *options) { o.keys = keys }
}

// Guard is one component of the API: register it, and its Ready as a readiness check, so a new replica takes no
// request before it knows the revocations a still valid token may hit.
type Guard struct {
	verifier    *auth.Verifier
	revocations *revocation.Watcher
	rotations   *rotation.Watcher
}

// New refuses a service without brokers: it could not learn a revocation.
func New(cfg Config, logger *slog.Logger, opts ...Option) (*Guard, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	brokers := cfg.Revocation.Brokers
	if len(brokers) == 0 {
		brokers = cfg.Brokers
	}
	if len(brokers) == 0 {
		return nil, errors.New("guard: AUTH_REVOCATION_BROKERS or KAFKA_BROKERS is required to read access revocations")
	}
	if o.keys == nil {
		if err := cfg.Auth.Validate(); err != nil {
			return nil, fmt.Errorf("guard: %w", err)
		}
		o.keys = auth.NewRemoteKeySet(cfg.Auth.JWKSURL, auth.WithRefresh(cfg.Auth.JWKSRefreshEvery, cfg.Auth.JWKSMinRefreshWait))
	}
	registry := revocation.NewRegistry(cfg.Revocation.Lookback)
	verifier, err := auth.NewVerifierWithKeys(o.keys, cfg.Auth, auth.WithRevocations(registry))
	if err != nil {
		return nil, fmt.Errorf("guard: %w", err)
	}
	revocations, err := revocation.NewWatcher(revocation.WatcherConfig{
		Brokers: brokers, Topic: cfg.Revocation.Topic, Lookback: cfg.Revocation.Lookback, Logger: logger,
	}, registry)
	if err != nil {
		return nil, fmt.Errorf("guard: %w", err)
	}
	rotations, err := rotation.NewWatcher(rotation.WatcherConfig{Brokers: brokers, Logger: logger}, o.keys)
	if err != nil {
		return nil, fmt.Errorf("guard: %w", err)
	}
	return &Guard{verifier: verifier, revocations: revocations, rotations: rotations}, nil
}

// Verifier goes to auth.NewMiddleware, which takes the DPoP origins and the trusted proxies from it.
func (g *Guard) Verifier() *auth.Verifier { return g.verifier }

func (g *Guard) Name() string { return name }

// Ready is an app.ReadinessCheck.
func (g *Guard) Ready(ctx context.Context) error { return g.revocations.Ready(ctx) }

func (g *Guard) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := make(chan error, 2)
	go func() { stopped <- g.revocations.Run(ctx) }()
	go func() { stopped <- g.rotations.Run(ctx) }()
	err := <-stopped
	cancel()
	return errors.Join(err, <-stopped)
}
