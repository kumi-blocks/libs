package license

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

const instrumentationName = "github.com/kumi-blocks/libs/kumi-license/go"

type State string

const (
	StateActive   State = "active"
	StateExpiring State = "expiring"
	StateExpired  State = "expired"
)

// Status is the license now. RegistryMatches compares it with the tenants file VerifyRegistry saw last, and is false
// while it saw none.
type Status struct {
	License         License
	State           State
	DaysRemaining   int
	RegistryMatches bool
}

type registryMode int

const (
	registryModeUnset registryMode = iota
	registryModeFile
	registryModeFeed
)

type Checker struct {
	cfg      Config
	verifier *Verifier
	clock    clock.Clock
	logger   *slog.Logger

	mu           sync.RWMutex
	license      License
	registryMode registryMode
	registryHash string
}

type CheckerOption func(*Checker)

func WithClock(c clock.Clock) CheckerOption {
	return func(ch *Checker) { ch.clock = c }
}

func NewChecker(cfg Config, verifier *Verifier, logger *slog.Logger, opts ...CheckerOption) (*Checker, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	c := &Checker{cfg: cfg, verifier: verifier, clock: clock.System(), logger: logger}
	for _, opt := range opts {
		opt(c)
	}
	l, err := c.readLicense()
	if err != nil {
		return nil, err
	}
	c.license = l
	c.logStatus(context.Background())
	return c, nil
}

func (c *Checker) Check(ctx context.Context) error {
	l, err := c.readLicense()
	if err != nil {
		c.logger.ErrorContext(ctx, "license file rejected, keeping the previous license", "error", err, "file", c.cfg.File)
		c.logStatus(ctx)
		return err
	}
	c.mu.Lock()
	c.license = l
	c.mu.Unlock()
	c.logStatus(ctx)
	return nil
}

// RequireRegistryMode refuses a license that does not fit where the tenants come from: one with registry_sha256 needs a
// tenants file, one without it needs the feed of Kanri. Otherwise a customer could skip the check by pointing the
// registry to its own Kafka (ADR 39 section 2). It holds for every license read later. migrate up does not call it.
func (c *Checker) RequireRegistryMode(file bool) error {
	mode := registryModeFeed
	if file {
		mode = registryModeFile
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := checkRegistryMode(c.license, mode); err != nil {
		return err
	}
	c.registryMode = mode
	return nil
}

func checkRegistryMode(l License, mode registryMode) error {
	switch {
	case mode == registryModeFile && l.RegistrySHA256 == "":
		return fmt.Errorf("%w: license %s has no registry_sha256 and the tenants come from a file", ErrRegistryMode, l.ID)
	case mode == registryModeFeed && l.RegistrySHA256 != "":
		return fmt.Errorf("%w: license %s has registry_sha256 and the tenants do not come from a file", ErrRegistryMode, l.ID)
	default:
		return nil
	}
}

// VerifyRegistry refuses a tenants file that is not the one the license was issued with, by its exact bytes. The two
// files are replaced together but read apart, so a mismatch reads the license again before it refuses.
func (c *Checker) VerifyRegistry(ctx context.Context, raw []byte) error {
	hash := HashRegistry(raw)
	c.mu.Lock()
	c.registryHash = hash
	c.mu.Unlock()
	if c.ReadStatus().RegistryMatches {
		return nil
	}
	checkErr := c.Check(ctx)
	status := c.ReadStatus()
	if status.RegistryMatches {
		return nil
	}
	return errors.Join(fmt.Errorf("%w: license %s expects %q, the file has %q",
		ErrRegistryMismatch, status.License.ID, status.License.RegistrySHA256, hash), checkErr)
}

func (c *Checker) ReadStatus() Status {
	c.mu.RLock()
	l, registryHash := c.license, c.registryHash
	c.mu.RUnlock()
	now := c.clock.Now()
	remaining := l.ExpiresAt.Sub(now)
	status := Status{
		License: l, State: StateActive, DaysRemaining: int(math.Floor(remaining.Hours() / 24)),
		RegistryMatches: registryHash != "" && registryHash == l.RegistrySHA256,
	}
	switch {
	case !now.Before(l.ExpiresAt):
		status.State = StateExpired
	case remaining <= l.readWarnPeriod():
		status.State = StateExpiring
	}
	return status
}

func (c *Checker) RequireActive(context.Context) error {
	status := c.ReadStatus()
	if status.State == StateExpired {
		return errs.Newf(errs.LicenseExpired, "license %s expired at %s", status.License.ID, status.License.ExpiresAt.Format(time.RFC3339))
	}
	return nil
}

func (c *Checker) NewMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := c.RequireActive(r.Context()); err != nil {
				c.writeProblem(w, r, err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (c *Checker) RegisterMetrics() (metric.Registration, error) {
	meter := otel.Meter(instrumentationName)
	gauge, err := meter.Int64ObservableGauge("kumi.license.days_remaining",
		metric.WithDescription("days until the license expires, negative after it expired"), metric.WithUnit("d"))
	if err != nil {
		return nil, err
	}
	mismatch, err := meter.Int64ObservableGauge("kumi.license.registry_mismatch",
		metric.WithDescription("1 while the tenants file is not the one of the license; absent where the tenants do not come from a file"))
	if err != nil {
		return nil, err
	}
	return meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		status := c.ReadStatus()
		o.ObserveInt64(gauge, int64(status.DaysRemaining))
		if c.hasSeenRegistry() {
			o.ObserveInt64(mismatch, countMismatch(status))
		}
		return nil
	}, gauge, mismatch)
}

func (c *Checker) hasSeenRegistry() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.registryHash != ""
}

func countMismatch(status Status) int64 {
	if status.RegistryMatches {
		return 0
	}
	return 1
}

func (c *Checker) readLicense() (License, error) {
	raw, err := os.ReadFile(c.cfg.File)
	if err != nil {
		return License{}, fmt.Errorf("license: read %s: %w", c.cfg.File, err)
	}
	l, err := c.verifier.Verify(raw)
	if err != nil {
		return License{}, err
	}
	switch {
	case c.cfg.Product != "" && !l.Covers(c.cfg.Product):
		return License{}, invalidf("product %q is not licensed", c.cfg.Product)
	case c.clock.Now().Before(l.NotBefore):
		return License{}, invalidf("license is not valid before %s", l.NotBefore.Format(time.RFC3339))
	}
	c.mu.RLock()
	mode := c.registryMode
	c.mu.RUnlock()
	if err := checkRegistryMode(l, mode); err != nil {
		return License{}, err
	}
	return l, nil
}

func (c *Checker) logStatus(ctx context.Context) {
	status := c.ReadStatus()
	attrs := []any{"license_id", status.License.ID, "customer", status.License.Customer, "expires_at", status.License.ExpiresAt, "days_remaining", status.DaysRemaining}
	switch status.State {
	case StateExpired:
		c.logger.ErrorContext(ctx, "license expired, admin operations and upgrades are refused", attrs...)
	case StateExpiring:
		c.logger.WarnContext(ctx, "license expires soon", attrs...)
	default:
		c.logger.InfoContext(ctx, "license valid", attrs...)
	}
}

func (c *Checker) writeProblem(w http.ResponseWriter, r *http.Request, err error) {
	ctx := r.Context()
	c.logger.InfoContext(ctx, "request refused by expired license", "error", err)
	traceID := ""
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		traceID = sc.TraceID().String()
	}
	if werr := errs.WriteProblem(w, errs.ToProblem(err, r.URL.Path, traceID)); werr != nil {
		c.logger.WarnContext(ctx, "write problem response failed", "error", werr)
	}
}
