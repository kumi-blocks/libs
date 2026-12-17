package registry

import (
	"bytes"
	"context"
	"encoding/json"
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
	Logger      *slog.Logger
	Clock       clock.Clock
}

// FileFeed loads the registry from a JSON list of records (the BYOC tenants.json) and reads it again on every
// interval, since a mounted Secret changes without a restart. A bad file keeps the last good state.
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
	if err := f.Reload(); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *FileFeed) Name() string { return fileFeedName }

// Ready always passes: the first good read happened in NewFileFeed.
func (f *FileFeed) Ready(context.Context) error { return nil }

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
			if err := f.Reload(); err != nil {
				f.logger.ErrorContext(ctx, "tenant file rejected, keeping the last good one", "error", err)
			}
		}
	}
}

func (f *FileFeed) Reload() error {
	records, err := ReadFile(f.cfg.Path)
	if err != nil {
		return err
	}
	f.registry.Replace(BuildFrom(records))
	f.fresh.markFresh()
	return nil
}

// ReadFile parses a tenants file: a JSON array of records, each one validated, no tenant twice.
func ReadFile(path string) ([]Record, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("registry: read tenants file: %w", err)
	}
	var items []json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&items); err != nil {
		return nil, fmt.Errorf("registry: tenants file %s is not a JSON array: %w", path, err)
	}
	records := make([]Record, 0, len(items))
	seen := make(map[string]bool, len(items))
	for i, item := range items {
		rec, err := ParseRecord(item)
		if err != nil {
			return nil, fmt.Errorf("registry: tenants file %s, entry %d: %w", path, i, err)
		}
		if seen[rec.TenantID.String()] {
			return nil, fmt.Errorf("registry: tenants file %s has tenant %s twice", path, rec.TenantID)
		}
		seen[rec.TenantID.String()] = true
		records = append(records, rec)
	}
	return records, nil
}
