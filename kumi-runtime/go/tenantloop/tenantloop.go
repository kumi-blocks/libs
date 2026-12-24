// Package tenantloop runs the background work of a service once per tenant of the tenant registry. It is the only
// supervisor of the services: a tenant that shows up later is served without a restart, one that leaves stops, and what
// runs for a tenant follows its extension switch and the erasure of its data (ADR 21, ADR 41, ADR 44).
package tenantloop

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	DefaultScan   = 5 * time.Second
	DefaultSpread = 5 * time.Second

	instrumentationName = "github.com/kumi-blocks/libs/kumi-runtime/go/tenantloop"
)

// Mode is what a tenant needs from the loops now.
type Mode string

const (
	// Serving is a tenant in any status, with the extension on where the service is one: a suspended tenant still has
	// work to finish (ADR 21 section 3).
	Serving Mode = "serving"
	// Idle is a tenant with the extension off (ADR 41 section 4).
	Idle Mode = "idle"
	// Draining is a closed tenant about to be erased: nothing makes business data, and what exists is still published.
	Draining Mode = "draining"
	// Erasing goes from the order to erase to the end, a pause included.
	Erasing Mode = "erasing"
)

var modes = []Mode{Serving, Idle, Draining, Erasing}

// Every is the interval of a loop in each mode. A loop does not run in a mode it does not name, so a new loop stops
// during an erasure unless it says otherwise.
type Every map[Mode]time.Duration

// Loop is work that repeats for each tenant, with the tenant in the context.
type Loop struct {
	Name  string
	Every Every
	// Build makes the work of one tenant once, when the tenant shows up. What it keeps lasts across the modes.
	Build func(tenant tenancy.Tenant) (func(ctx context.Context) error, error)
}

// Shared is the Build of work that keeps nothing per tenant.
func Shared(run func(ctx context.Context) error) func(tenancy.Tenant) (func(context.Context) error, error) {
	return func(tenancy.Tenant) (func(context.Context) error, error) { return run, nil }
}

// Tenants is the tenant registry: every tenant in any status, until its tombstone.
type Tenants interface {
	ListTenants() []tenancy.Tenant
}

type Config struct {
	// Name tells apart two supervisors of one process.
	Name    string
	Tenants Tenants
	Loops   []Loop
	// WaitLoaded is registry.Feed.WaitLoaded. While the registry loads, an old version of a tenant can say that the
	// extension is off or that there is no erasure.
	WaitLoaded func(ctx context.Context) error
	// Serves leaves out the tenants with no data in this service, such as those of a kind. Nil serves every tenant.
	Serves func(tenant tenancy.Tenant) bool
	// IsOn is the extension switch. Nil is a product, which has none.
	IsOn func(tenantID ids.UUID) bool
	// Scan is how often the supervisor reads the registry and the switches again: no event arrives at the instant a
	// switch takes effect.
	Scan time.Duration
	// Spread is the longest wait for the first run of a loop, drawn at random, so that a process that starts does not
	// run every tenant at once and an hourly loop does not wait an hour.
	Spread time.Duration
	Logger *slog.Logger
}

func (c *Config) normalize() error {
	switch {
	case c.Name == "":
		return errors.New("tenantloop: Name is required")
	case c.Tenants == nil:
		return errors.New("tenantloop: Tenants is required")
	case c.WaitLoaded == nil:
		return errors.New("tenantloop: WaitLoaded is required")
	case len(c.Loops) == 0:
		return errors.New("tenantloop: at least one loop is required")
	}
	names := make(map[string]bool, len(c.Loops))
	for _, l := range c.Loops {
		if err := l.validate(); err != nil {
			return err
		}
		if names[l.Name] {
			return fmt.Errorf("tenantloop: two loops named %q", l.Name)
		}
		names[l.Name] = true
	}
	if c.Scan <= 0 {
		c.Scan = DefaultScan
	}
	if c.Spread <= 0 {
		c.Spread = DefaultSpread
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	return nil
}

func (l Loop) validate() error {
	if l.Name == "" || l.Build == nil || len(l.Every) == 0 {
		return fmt.Errorf("tenantloop: loop %q needs a name, a Build and an interval", l.Name)
	}
	for mode, interval := range l.Every {
		if !slices.Contains(modes, mode) {
			return fmt.Errorf("tenantloop: loop %q has unknown mode %q", l.Name, mode)
		}
		if interval <= 0 {
			return fmt.Errorf("tenantloop: loop %q has interval %s while %s", l.Name, interval, mode)
		}
	}
	return nil
}

// Supervisor is an app.Component.
type Supervisor struct {
	cfg     Config
	tracer  trace.Tracer
	running map[ids.UUID]*tenantRun
}

type work func(ctx context.Context) error

// tenantRun is the loops of one tenant in one mode. stop starts no other iteration and lets the current ones end;
// abort cuts them short.
type tenantRun struct {
	mode  Mode
	work  []work
	left  bool
	stop  context.CancelFunc
	abort context.CancelFunc
	done  chan struct{}
}

func New(cfg Config) (*Supervisor, error) {
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	cfg.Logger = cfg.Logger.With("component", cfg.Name)
	return &Supervisor{cfg: cfg, tracer: otel.Tracer(instrumentationName), running: map[ids.UUID]*tenantRun{}}, nil
}

func (s *Supervisor) Name() string { return s.cfg.Name }

// ListModes is the modes each loop runs in. A service pins it in a test: a loop that forgets a mode stops in silence, and
// an outbox relay that stops while draining holds the erasure of the tenant.
func (s *Supervisor) ListModes() map[string][]Mode {
	table := make(map[string][]Mode, len(s.cfg.Loops))
	for _, l := range s.cfg.Loops {
		table[l.Name] = l.listModes(true)
	}
	return table
}

func (l Loop) listModes(runs bool) []Mode {
	var found []Mode
	for _, mode := range modes {
		if _, ok := l.Every[mode]; ok == runs {
			found = append(found, mode)
		}
	}
	return found
}

// logModes leaves out Idle for a product, which has no switch.
func (s *Supervisor) logModes(ctx context.Context) {
	for _, l := range s.cfg.Loops {
		stopped := l.listModes(false)
		if s.cfg.IsOn == nil {
			stopped = slices.DeleteFunc(stopped, func(m Mode) bool { return m == Idle })
		}
		s.cfg.Logger.InfoContext(ctx, "tenant loop registered", "loop", l.Name, "runs_in", l.listModes(true), "stopped_in", stopped)
	}
}

// Run returns when ctx ends and every loop has returned.
func (s *Supervisor) Run(ctx context.Context) error {
	s.logModes(ctx)
	if err := s.cfg.WaitLoaded(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("tenantloop: wait for the tenant registry: %w", err)
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	ticker := time.NewTicker(s.cfg.Scan)
	defer ticker.Stop()
	for {
		s.sync(ctx, &wg)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (s *Supervisor) sync(ctx context.Context, wg *sync.WaitGroup) {
	tenants := s.cfg.Tenants.ListTenants()
	listed := make(map[ids.UUID]bool, len(tenants))
	for _, tenant := range tenants {
		if s.cfg.Serves != nil && !s.cfg.Serves(tenant) {
			continue
		}
		listed[tenant.ID] = true
		mode, current := s.readMode(tenant), s.running[tenant.ID]
		if current != nil && !current.left && current.mode == mode {
			continue
		}
		next, err := s.start(ctx, wg, tenant, mode, current)
		if err != nil {
			s.cfg.Logger.ErrorContext(ctx, "start tenant loops failed", "tenant_id", tenant.ID.String(), "error", err)
			continue
		}
		s.running[tenant.ID] = next
		s.cfg.Logger.InfoContext(ctx, "tenant loops started", "tenant_id", tenant.ID.String(), "mode", string(mode))
	}
	for id, run := range s.running {
		if !listed[id] {
			s.leave(ctx, id, run)
		}
	}
}

func (s *Supervisor) readMode(tenant tenancy.Tenant) Mode {
	switch {
	case tenant.Erasure.ClosesEntry():
		return Erasing
	case tenant.Erasure == tenancy.ErasureDrain:
		return Draining
	case s.cfg.IsOn != nil && !s.cfg.IsOn(tenant.ID):
		return Idle
	default:
		return Serving
	}
}

// leave keeps the run until its loops return, so a tenant that comes back waits for them.
func (s *Supervisor) leave(ctx context.Context, id ids.UUID, run *tenantRun) {
	if !run.left {
		run.left = true
		run.abort()
		s.cfg.Logger.InfoContext(ctx, "tenant loops stopped", "tenant_id", id.String())
	}
	select {
	case <-run.done:
		delete(s.running, id)
	default:
	}
}

// start runs the loops of mode once the ones of the previous mode ended, so two modes never work at the same time for
// one tenant.
func (s *Supervisor) start(ctx context.Context, wg *sync.WaitGroup, tenant tenancy.Tenant, mode Mode, previous *tenantRun) (*tenantRun, error) {
	run := &tenantRun{mode: mode, done: make(chan struct{})}
	if previous != nil {
		run.work = previous.work
	} else {
		var err error
		if run.work, err = s.buildWork(tenant); err != nil {
			return nil, err
		}
	}
	runCtx, abort := context.WithCancel(tenancy.WithTenant(ctx, tenant))
	pollCtx, stop := context.WithCancel(runCtx)
	run.stop, run.abort = stop, abort
	wg.Go(func() {
		defer close(run.done)
		defer abort()
		previous.finish()
		var polling sync.WaitGroup
		for i, l := range s.cfg.Loops {
			if interval, ok := l.Every[mode]; ok {
				polling.Go(func() { s.poll(pollCtx, runCtx, l.Name, interval, run.work[i]) })
			}
		}
		polling.Wait()
	})
	return run, nil
}

func (s *Supervisor) buildWork(tenant tenancy.Tenant) ([]work, error) {
	built := make([]work, 0, len(s.cfg.Loops))
	for _, l := range s.cfg.Loops {
		run, err := l.Build(tenant)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", l.Name, err)
		}
		built = append(built, run)
	}
	return built, nil
}

// finish waits for the loops of the previous mode. The idle ones are cut short: they catch up on what a tenant left
// behind, and a tenant that is back on must not wait for them nor have them end its new work.
func (r *tenantRun) finish() {
	if r == nil {
		return
	}
	if r.mode == Idle {
		r.abort()
	} else {
		r.stop()
	}
	<-r.done
}

// poll runs fn until pollCtx ends. An iteration gets runCtx, which outlives pollCtx, so a change of mode lets it end.
func (s *Supervisor) poll(pollCtx, runCtx context.Context, name string, interval time.Duration, fn work) {
	timer := time.NewTimer(rand.N(min(s.cfg.Spread, interval))) //nolint:gosec // jitter, not a secret
	defer timer.Stop()
	select {
	case <-pollCtx.Done():
		return
	case <-timer.C:
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for pollCtx.Err() == nil {
		s.runOnce(runCtx, name, fn)
		select {
		case <-pollCtx.Done():
		case <-ticker.C:
		}
	}
}

func (s *Supervisor) runOnce(ctx context.Context, name string, fn work) {
	tenant, _ := tenancy.FromContext(ctx)
	ctx, span := s.tracer.Start(ctx, name+".poll", trace.WithAttributes(attribute.String("kumi.tenant_id", tenant.ID.String())))
	defer span.End()
	if err := fn(ctx); err != nil && ctx.Err() == nil {
		span.RecordError(err)
		s.cfg.Logger.ErrorContext(ctx, "tenant loop failed", "loop", name, "tenant_id", tenant.ID.String(), "error", err)
	}
}
