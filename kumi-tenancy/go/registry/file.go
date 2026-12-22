package registry

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

const fileFeedName = "tenant-registry-file"

type FileConfig struct {
	Path        string
	ReloadEvery time.Duration
	StaleAfter  time.Duration
	Verify      FileVerifier
	Logger      *slog.Logger
	Clock       clock.Clock
}

// FileFeed loads the registry from a JSON list of records (the BYOC tenants.json) and reads it again on every
// interval, since a mounted Secret changes without a restart. A bad file, or one Verify refuses, keeps the last good
// state.
type FileFeed struct {
	cfg      FileConfig
	registry *Registry
	fresh    *freshness
	logger   *slog.Logger
}

// NewFileFeed reads the file once: a product does not start without a good one.
func NewFileFeed(cfg FileConfig, registry *Registry) (*FileFeed, error) {
	if cfg.Path == "" || registry == nil {
		return nil, fmt.Errorf("registry: file feed needs a path and a registry")
	}
	if cfg.ReloadEvery <= 0 {
		cfg.ReloadEvery = time.Minute
	}
	cfg.StaleAfter = max(cfg.StaleAfter, 2*cfg.ReloadEvery)
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Clock == nil {
		cfg.Clock = clock.System()
	}
	logger := cfg.Logger.With("component", fileFeedName, "path", cfg.Path)
	f := &FileFeed{cfg: cfg, registry: registry, fresh: newFreshness(cfg.Clock, cfg.StaleAfter, logger), logger: logger}
	if err := f.Reload(context.Background()); err != nil {
		return nil, err
	}
	registry.trackFreshness(f.fresh)
	return f, nil
}

func (f *FileFeed) Name() string { return fileFeedName }

// Ready always passes: the first good read happened in NewFileFeed.
func (f *FileFeed) Ready(context.Context) error { return nil }

// WaitLoaded returns at once, for the same reason.
func (f *FileFeed) WaitLoaded(context.Context) error { return nil }

func (f *FileFeed) Run(ctx context.Context) error {
	registration, err := registerMetrics(f.registry, f.fresh)
	if err != nil {
		return err
	}
	defer func() { _ = registration.Unregister() }()
	go f.fresh.watch(ctx)
	ticker := time.NewTicker(f.cfg.ReloadEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := f.Reload(ctx); err != nil {
				f.logger.ErrorContext(ctx, "tenant file rejected, keeping the last good one", "error", err)
			}
		}
	}
}

// Reload verifies and parses the same bytes, so the file cannot change between the two.
func (f *FileFeed) Reload(ctx context.Context) error {
	raw, err := os.ReadFile(f.cfg.Path)
	if err != nil {
		return fmt.Errorf("registry: read tenants file: %w", err)
	}
	if f.cfg.Verify != nil {
		if err = f.cfg.Verify(ctx, raw); err != nil {
			return fmt.Errorf("registry: tenants file %s refused: %w", f.cfg.Path, err)
		}
	}
	records, err := ParseFile(raw)
	if err != nil {
		return fmt.Errorf("%w (%s)", err, f.cfg.Path)
	}
	f.registry.Replace(BuildFrom(records))
	f.fresh.markFresh(f.cfg.Clock.Now())
	return nil
}
