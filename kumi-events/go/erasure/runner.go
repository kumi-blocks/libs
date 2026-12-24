package erasure

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const (
	DefaultInterval    = time.Minute
	DefaultRetryEvery  = 10 * time.Minute
	DefaultReportEvery = time.Hour
	DefaultBatch       = 1000
	DefaultPause       = 100 * time.Millisecond

	// restPerWork keeps the eraser at work one hundredth of the time, so that it meets about one request of the other
	// customers in a hundred. At a tenth of the time their p99 grew by a fifth. An erasure has days, and a batch that
	// takes longer, because the database is busy or the rows are heavy, is followed by a longer rest.
	restPerWork = 99

	// MinSimulatedFor is the time between the simulation and the first delete. It is not configurable: it is what gives
	// people three days to see an order that should not exist.
	MinSimulatedFor = 72 * time.Hour

	leaseTime = 2 * time.Minute

	reasonNotSimulated = "not_simulated_for_72_hours"
	reasonRemaining    = "rows_remaining"
	// orderClass names the blockers that are of the order and not of one class.
	orderClass = "order"
)

// errOrderChanged ends a pass whose order was paused, taken back or can no longer be trusted.
var errOrderChanged = errors.New("erasure: the order changed")

// Orders is the tenant registry. Kagi, which does not read it, answers from its own tenants.
type Orders interface {
	ListErasures() []registry.ErasureOrder
	// IsStale reports that the orders may be old. Nothing is deleted on an old order: a pause may be on its way.
	IsStale() bool
}

type Config struct {
	Product string
	Orders  Orders
	// Platform is registry.Registry.FindPlatformTenant: the tenant whose outbox has the reports.
	Platform func() (tenancy.Tenant, bool)
	// WaitLoaded is registry.Feed.WaitLoaded.
	WaitLoaded func(ctx context.Context) error
	DB         Transactor
	// Classes are erased in this order. Objects of a bucket come before the rows that point to them, so a crash leaves
	// no object without an owner.
	Classes []Class
	// Interval is how often the orders are read. RetryEvery is how often a blocked step is tried again, and ReportEvery
	// how often the last report is sent again while the order stands, so a lost one heals.
	Interval    time.Duration
	RetryEvery  time.Duration
	ReportEvery time.Duration
	Batch       int
	// Pause is the shortest rest between two batches.
	Pause  time.Duration
	Clock  clock.Clock
	Logger *slog.Logger
}

func (c *Config) normalize() error {
	switch {
	case !namePattern.MatchString(c.Product):
		return fmt.Errorf("erasure: product %q does not match %s", c.Product, namePattern)
	case c.Orders == nil || c.Platform == nil || c.WaitLoaded == nil || c.DB == nil:
		return errors.New("erasure: Orders, Platform, WaitLoaded and DB are required")
	case len(c.Classes) == 0:
		return errors.New("erasure: at least one class is required")
	}
	names := map[string]bool{}
	for _, class := range c.Classes {
		if err := class.validate(); err != nil {
			return err
		}
		if names[class.Name] {
			return fmt.Errorf("erasure: two classes named %s", class.Name)
		}
		names[class.Name] = true
	}
	setDefault(&c.Interval, DefaultInterval)
	setDefault(&c.RetryEvery, DefaultRetryEvery)
	setDefault(&c.ReportEvery, DefaultReportEvery)
	setDefault(&c.Batch, DefaultBatch)
	setDefault(&c.Pause, DefaultPause)
	if c.Clock == nil {
		c.Clock = clock.System()
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	return nil
}

func setDefault[T time.Duration | int](value *T, fallback T) {
	if *value <= 0 {
		*value = fallback
	}
}

// Runner is an app.Component. It takes one erasure at a time, and one replica of the service erases at a time.
type Runner struct {
	cfg    Config
	holder ids.UUID
	// tried is when this replica last finished a pass over each erasure.
	tried map[ids.UUID]time.Time
}

func NewRunner(cfg Config) (*Runner, error) {
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	cfg.Logger = cfg.Logger.With("component", "tenant-erasure")
	return &Runner{cfg: cfg, holder: ids.NewV7(), tried: map[ids.UUID]time.Time{}}, nil
}

func (r *Runner) Name() string { return "tenant-erasure" }

func (r *Runner) Run(ctx context.Context) error {
	if err := r.cfg.WaitLoaded(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("erasure: wait for the tenant registry: %w", err)
	}
	ticker := time.NewTicker(r.cfg.Interval)
	defer ticker.Stop()
	for {
		if err := r.RunOnce(ctx); err != nil && ctx.Err() == nil {
			r.cfg.Logger.ErrorContext(ctx, "tenant erasure failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// RunOnce goes through every order. A failure in one tenant does not stop the next.
func (r *Runner) RunOnce(ctx context.Context) error {
	orders := r.cfg.Orders.ListErasures()
	if len(orders) == 0 {
		return nil
	}
	platform, ok := r.cfg.Platform()
	if !ok {
		return errors.New("erasure: there are orders and no platform tenant to report to")
	}
	var problems []error
	for _, order := range orders {
		if ctx.Err() != nil {
			break
		}
		if err := checkOrder(order, platform); err != nil {
			problems = append(problems, err)
			continue
		}
		p := pass{Runner: r, order: order, store: store{db: r.cfg.DB, product: r.cfg.Product, platform: platform, holder: r.holder, lease: leaseTime}}
		if err := p.run(ctx); err != nil && !errors.Is(err, errOrderChanged) {
			problems = append(problems, fmt.Errorf("tenant %s, %s: %w", order.Tenant.ID, order.Tenant.Erasure, err))
		}
	}
	return errors.Join(problems...)
}

// checkOrder repeats the checks of the registry, so that one mistake in Kanri or in the reader is not enough.
func checkOrder(order registry.ErasureOrder, platform tenancy.Tenant) error {
	tenant := order.Tenant
	switch {
	case order.ID.IsNil() || tenant.ID.IsNil():
		return errors.New("erasure: order without an id or a tenant")
	case !tenant.Erasure.IsKnown():
		return fmt.Errorf("erasure: tenant %s has unknown mode %q", tenant.ID, tenant.Erasure)
	case tenant.Status != tenancy.StatusClosed:
		return fmt.Errorf("erasure: tenant %s is %s, not closed", tenant.ID, tenant.Status)
	case tenant.Kind == tenancy.KindPlatform || tenant.ID == platform.ID:
		return fmt.Errorf("erasure: tenant %s is the platform", tenant.ID)
	}
	return nil
}

// pass is one visit to one order.
type pass struct {
	*Runner
	order    registry.ErasureOrder
	store    store
	leasedAt time.Time
}

func (p *pass) run(ctx context.Context) (err error) {
	st, ok, err := p.store.claim(ctx, p.order)
	if err != nil || !ok {
		return err
	}
	p.leasedAt = time.Now()
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		err = errors.Join(err, p.store.release(releaseCtx, p.order.ID))
	}()
	now := p.cfg.Clock.Now()
	if !p.isDue(st, now) {
		return nil
	}
	mode := p.order.Tenant.Erasure
	report := Report{ErasureID: p.order.ID, TenantID: p.order.Tenant.ID, Mode: mode, Classes: []ClassReport{}, Blockers: []Blocker{}}
	if mode == tenancy.ErasureSimulate && st.report != nil && st.report.Mode == mode && st.report.Result == Done {
		report = *st.report
	} else if err := p.fill(tenancy.WithTenant(ctx, p.order.Tenant), &report, st); err != nil {
		return err
	}
	p.tried[p.order.ID] = now
	report.Result = Done
	if len(report.Blockers) > 0 {
		report.Result = Blocked
	}
	report.OccurredAt = p.cfg.Clock.Now()
	if st.report != nil && now.Sub(st.reportedAt) < p.cfg.ReportEvery && isSameReport(*st.report, report) {
		return nil
	}
	if err := p.store.publish(ctx, report, st.version+1); err != nil {
		return err
	}
	p.cfg.Logger.InfoContext(ctx, "tenant erasure reported", "tenant_id", report.TenantID.String(), "erasure_id", report.ErasureID.String(),
		"mode", string(mode), "result", string(report.Result), "blockers", report.Blockers)
	return nil
}

// isDue keeps the counts of a long quarantine to one an hour. A blocked drain or erasure is tried more often.
func (p *pass) isDue(st state, now time.Time) bool {
	mode := p.order.Tenant.Erasure
	if st.report == nil || st.report.Mode != mode {
		return true
	}
	age := now.Sub(st.reportedAt)
	if st.report.Result == Blocked && (mode == tenancy.ErasureDrain || mode == tenancy.ErasureErase) {
		return age >= p.cfg.ReportEvery || now.Sub(p.tried[p.order.ID]) >= p.cfg.RetryEvery
	}
	return age >= p.cfg.ReportEvery
}

func (p *pass) fill(ctx context.Context, report *Report, st state) error {
	switch report.Mode {
	case tenancy.ErasureDrain:
		return p.findBlockers(ctx, report)
	case tenancy.ErasureSimulate:
		if err := p.findBlockers(ctx, report); err != nil {
			return err
		}
		return p.countFound(ctx, report)
	case tenancy.ErasureErase:
		if st.simulatedAt == nil || p.cfg.Clock.Now().Sub(*st.simulatedAt) < MinSimulatedFor {
			report.Blockers = append(report.Blockers, Blocker{Class: orderClass, Reason: reasonNotSimulated})
			return nil
		}
		return p.erase(ctx, report, st)
	default:
		return p.countRemaining(ctx, report, st.baseline)
	}
}

func (p *pass) findBlockers(ctx context.Context, report *Report) error {
	for _, class := range p.cfg.Classes {
		if _, err := p.isBlocked(ctx, class, report); err != nil {
			return err
		}
	}
	return nil
}

func (p *pass) isBlocked(ctx context.Context, class Class, report *Report) (bool, error) {
	if class.Block == nil {
		return false, nil
	}
	reason, err := class.Block(ctx, report.Mode)
	if err != nil {
		return false, fmt.Errorf("check %s: %w", class.Name, err)
	}
	if reason != "" {
		report.Blockers = append(report.Blockers, Blocker{Class: class.Name, Reason: reason})
	}
	return reason != "", nil
}

func (p *pass) countFound(ctx context.Context, report *Report) error {
	for _, class := range p.cfg.Classes {
		found, err := p.count(ctx, class)
		if err != nil {
			return err
		}
		report.Classes = append(report.Classes, ClassReport{Name: class.Name, Found: found, Remaining: found, Retained: class.Retained})
	}
	return nil
}

func (p *pass) count(ctx context.Context, class Class) (int64, error) {
	if err := p.keepLease(ctx); err != nil {
		return 0, err
	}
	n, err := class.Count(ctx)
	if err != nil {
		return 0, fmt.Errorf("count %s: %w", class.Name, err)
	}
	return n, nil
}

// erase counts everything once before the first delete, then deletes class by class. A blocked class waits and the
// others go.
func (p *pass) erase(ctx context.Context, report *Report, st state) error {
	if st.baseline == nil {
		st.baseline = map[string]int64{}
		for _, class := range p.cfg.Classes {
			found, err := p.count(ctx, class)
			if err != nil {
				return err
			}
			st.baseline[class.Name] = found
		}
		if err := p.store.saveBaseline(ctx, p.order.ID, st.baseline); err != nil {
			return err
		}
	}
	for _, class := range p.cfg.Classes {
		if class.Erase == nil {
			continue
		}
		blocked, err := p.isBlocked(ctx, class, report)
		if err != nil {
			return err
		}
		if blocked {
			continue
		}
		if err := p.eraseClass(ctx, class); err != nil {
			return err
		}
	}
	return p.countRemaining(ctx, report, st.baseline)
}

func (p *pass) eraseClass(ctx context.Context, class Class) error {
	var total int64
	for {
		if err := p.checkStillOrdered(); err != nil {
			return err
		}
		if err := p.keepLease(ctx); err != nil {
			return err
		}
		start := time.Now()
		deleted, err := class.Erase(ctx, p.cfg.Batch)
		if err != nil {
			return fmt.Errorf("erase %s: %w", class.Name, err)
		}
		if deleted == 0 {
			break
		}
		total += deleted
		if err := wait(ctx, computeRest(time.Since(start), p.cfg.Pause)); err != nil {
			return err
		}
	}
	if total > 0 {
		p.cfg.Logger.InfoContext(ctx, "tenant data erased", "tenant_id", p.order.Tenant.ID.String(), "class", class.Name, "deleted", total)
	}
	return nil
}

// computeRest ends before the lease does, so that another replica does not take over an eraser at rest.
func computeRest(worked, shortest time.Duration) time.Duration {
	return max(shortest, min(worked*restPerWork, leaseTime/4))
}

// checkStillOrdered reads the order again before each delete, so a pause stops the next batch.
func (p *pass) checkStillOrdered() error {
	if p.cfg.Orders.IsStale() {
		return errors.New("the tenant registry is stale, so nothing is erased")
	}
	for _, order := range p.cfg.Orders.ListErasures() {
		if order == p.order {
			return nil
		}
	}
	return errOrderChanged
}

// countRemaining trusts the baseline for a retained class: its entry is closed, and counting a whole ledger every hour
// for a month says nothing new.
func (p *pass) countRemaining(ctx context.Context, report *Report, baseline map[string]int64) error {
	waiting := map[string]bool{}
	for _, b := range report.Blockers {
		waiting[b.Class] = true
	}
	for _, class := range p.cfg.Classes {
		found, counted := baseline[class.Name]
		if class.Retained != "" && counted {
			report.Classes = append(report.Classes, ClassReport{Name: class.Name, Found: found, Remaining: found, Retained: class.Retained})
			continue
		}
		remaining, err := p.count(ctx, class)
		if err != nil {
			return err
		}
		found = max(found, remaining)
		report.Classes = append(report.Classes, ClassReport{Name: class.Name, Found: found, Deleted: found - remaining, Remaining: remaining, Retained: class.Retained})
		if class.Retained == "" && remaining > 0 && !waiting[class.Name] && report.Mode != tenancy.ErasurePaused {
			report.Blockers = append(report.Blockers, Blocker{Class: class.Name, Reason: reasonRemaining})
		}
	}
	return nil
}

func (p *pass) keepLease(ctx context.Context) error {
	if time.Since(p.leasedAt) < leaseTime/4 {
		return nil
	}
	_, ok, err := p.store.claim(ctx, p.order)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("another replica took the lease")
	}
	p.leasedAt = time.Now()
	return nil
}

func isSameReport(a, b Report) bool {
	a.OccurredAt, b.OccurredAt = time.Time{}, time.Time{}
	return reflect.DeepEqual(a, b)
}

func wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
