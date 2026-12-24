//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	"github.com/kumi-blocks/libs/kumi-events/go/erasure"
)

const erasureDDL = `
CREATE TABLE parents (tenant_id uuid NOT NULL, id uuid NOT NULL, PRIMARY KEY (tenant_id, id));
CREATE TABLE children (tenant_id uuid NOT NULL, id uuid NOT NULL, parent_id uuid NOT NULL, PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, parent_id) REFERENCES parents (tenant_id, id));
CREATE TABLE books (tenant_id uuid NOT NULL, id uuid NOT NULL, at date NOT NULL, PRIMARY KEY (tenant_id, id, at)) PARTITION BY RANGE (at);
CREATE TABLE books_a PARTITION OF books FOR VALUES FROM ('2026-01-01') TO ('2026-07-01');
CREATE TABLE books_b PARTITION OF books FOR VALUES FROM ('2026-07-01') TO ('2027-01-01');
DO $$ DECLARE t text; BEGIN FOREACH t IN ARRAY ARRAY['parents', 'children', 'books', 'books_a', 'books_b'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('CREATE POLICY tenant ON %I USING (tenant_id = current_setting(''kumi.tenant_id'')::uuid)', t);
END LOOP; END $$`

// fakeOrders is the registry of the test, which it changes as Kanri would.
type fakeOrders struct {
	mu    sync.Mutex
	list  []registry.ErasureOrder
	stale bool
}

func (f *fakeOrders) ListErasures() []registry.ErasureOrder {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.list)
}

func (f *fakeOrders) IsStale() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stale
}

func (f *fakeOrders) setMode(mode tenancy.ErasureMode) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list[0].Tenant.Erasure = mode
}

type erasureHarness struct {
	t        *testing.T
	clock    *clock.Fake
	orders   *fakeOrders
	platform tenancy.Tenant
	erased   tenancy.Tenant
	other    tenancy.Tenant
	classes  []erasure.Class
	before   map[string]string
}

func newErasureHarness(t *testing.T) *erasureHarness {
	t.Helper()
	h := &erasureHarness{t: t, clock: clock.NewFake(time.Now()), platform: tenancy.Tenant{ID: ids.NewV7(), Kind: tenancy.KindPlatform},
		erased: tenancy.Tenant{ID: ids.NewV7(), Kind: tenancy.KindSaaS, Status: tenancy.StatusClosed, Erasure: tenancy.ErasureSimulate}, other: tenancy.Tenant{ID: ids.NewV7()}}
	h.orders = &fakeOrders{list: []registry.ErasureOrder{{ID: ids.NewV7(), Tenant: h.erased}}}
	h.classes = []erasure.Class{
		erasure.EraseTables(database, "family", "children", "parents"), erasure.EraseTables(database, "books", "books"),
		erasure.RetainTables(database, "effects", "legal_hold", "effects"), erasure.EraseTables(database, "inbox", "inbox"), erasure.EraseOutbox(database),
	}
	for _, tenant := range []tenancy.Tenant{h.erased, h.other} {
		h.exec(tenant, `INSERT INTO parents SELECT $1, uuidv7() FROM generate_series(1, 30)`, tenant.ID)
		h.exec(tenant, `INSERT INTO children SELECT $1, uuidv7(), id FROM parents, generate_series(1, 3)`, tenant.ID)
		h.exec(tenant, `INSERT INTO books SELECT $1, uuidv7(), '2026-01-01'::date + n * 10 FROM generate_series(1, 30) n`, tenant.ID)
		h.exec(tenant, `INSERT INTO effects (consumer, event_id, value) SELECT 'c', uuidv7(), 'v' FROM generate_series(1, 7)`)
		h.exec(tenant, `INSERT INTO inbox (tenant_id, consumer, event_id) SELECT $1, 'c', uuidv7() FROM generate_series(1, 5)`, tenant.ID)
		writeOutbox(t.Context(), t, tenant, outbox.Message{AggregateType: "hold", AggregateID: "1", EventType: "kura.hold.created.v1", Topic: "kura.hold.v1", Payload: []byte("{}")})
		h.exec(tenant, `UPDATE outbox SET published_at = now()`)
	}
	h.before = h.dump(h.other)
	return h
}

func (h *erasureHarness) exec(tenant tenancy.Tenant, sql string, args ...any) {
	h.t.Helper()
	err := database.InTx(tenancy.WithTenant(context.Background(), tenant), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
	if err != nil {
		h.t.Fatal(err)
	}
}

// dump is every row of the tenant, table by table, read by a superuser.
func (h *erasureHarness) dump(tenant tenancy.Tenant) map[string]string {
	h.t.Helper()
	rows := map[string]string{}
	for _, table := range []string{"parents", "children", "books", "effects", "inbox", "outbox"} {
		var all string
		if err := admin.QueryRow(h.t.Context(), "SELECT coalesce(string_agg(x::text, '|' ORDER BY x::text), '') FROM "+sharedSchema+"."+table+" x WHERE tenant_id = $1",
			tenant.ID).Scan(&all); err != nil {
			h.t.Fatal(err)
		}
		rows[table] = all
	}
	return rows
}

func (h *erasureHarness) newRunner(change func(*erasure.Config)) *erasure.Runner {
	h.t.Helper()
	cfg := erasure.Config{Product: "kura", Orders: h.orders, Platform: func() (tenancy.Tenant, bool) { return h.platform, true },
		WaitLoaded: func(context.Context) error { return nil }, DB: database, Classes: h.classes, Batch: 7, Pause: time.Microsecond, Clock: h.clock, Logger: quiet}
	if change != nil {
		change(&cfg)
	}
	r, err := erasure.NewRunner(cfg)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *erasureHarness) run(r *erasure.Runner) {
	h.t.Helper()
	if err := r.RunOnce(h.t.Context()); err != nil {
		h.t.Fatal(err)
	}
}

func (h *erasureHarness) listReports() []erasure.Report {
	h.t.Helper()
	rows, err := admin.Query(h.t.Context(), "SELECT payload FROM "+sharedSchema+".outbox WHERE tenant_id = $1 AND topic = 'kura.erasure.v1' ORDER BY aggregate_version", h.platform.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	payloads, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		h.t.Fatal(err)
	}
	reports := make([]erasure.Report, len(payloads))
	for i, payload := range payloads {
		if reports[i], err = erasure.ParseReport(payload); err != nil {
			h.t.Fatal(err)
		}
	}
	return reports
}

func (h *erasureHarness) last() erasure.Report {
	h.t.Helper()
	reports := h.listReports()
	if len(reports) == 0 {
		h.t.Fatal("no report")
	}
	return reports[len(reports)-1]
}

func (h *erasureHarness) checkOtherIntact() {
	h.t.Helper()
	h.checkSame(h.other, h.before)
}

func (h *erasureHarness) checkSame(tenant tenancy.Tenant, before map[string]string) {
	h.t.Helper()
	for table, rows := range h.dump(tenant) {
		if rows != before[table] {
			h.t.Errorf("%s of tenant %s changed", table, tenant.ID)
		}
	}
}

func (h *erasureHarness) checkErased() {
	h.t.Helper()
	for table, rows := range h.dump(h.erased) {
		if (rows != "") != (table == "effects") {
			h.t.Errorf("%s of the erased tenant has %d bytes", table, len(rows))
		}
	}
}

var wantErased = []erasure.ClassReport{
	{Name: "family", Found: 120, Deleted: 120}, {Name: "books", Found: 30, Deleted: 30}, {Name: "effects", Found: 7, Remaining: 7, Retained: "legal_hold"},
	{Name: "inbox", Found: 5, Deleted: 5}, {Name: "outbox", Found: 1, Deleted: 1},
}

func TestAnErasureGoesFromTheSimulationToTheSecondCount(t *testing.T) {
	h := newErasureHarness(t)
	r := h.newRunner(nil)
	untouched := h.dump(h.erased)

	h.run(r)
	simulated := h.last()
	if simulated.Result != erasure.Done || simulated.Classes[0] != (erasure.ClassReport{Name: "family", Found: 120, Remaining: 120}) {
		t.Fatalf("simulation = %+v", simulated)
	}
	h.orders.setMode(tenancy.ErasureDrain)
	h.run(r)
	if drained := h.last(); drained.Mode != tenancy.ErasureDrain || drained.Result != erasure.Done {
		t.Fatalf("drain = %+v", drained)
	}
	h.checkSame(h.erased, untouched)

	h.clock.Advance(erasure.MinSimulatedFor)
	h.orders.setMode(tenancy.ErasureErase)
	h.run(r)
	erased := h.last()
	if erased.Result != erasure.Done || !slices.Equal(erased.Classes, wantErased) {
		t.Fatalf("erasure = %+v, want %+v", erased, wantErased)
	}
	h.checkErased()

	h.orders.setMode(tenancy.ErasureVerify)
	h.run(r)
	if verified := h.last(); verified.Result != erasure.Done || !slices.Equal(verified.Classes, wantErased) {
		t.Fatalf("second count = %+v", verified)
	}
	h.checkOtherIntact()
	if n := len(h.listReports()); n != 4 {
		t.Errorf("%d reports, want one a step", n)
	}
	h.run(r)
	if n := len(h.listReports()); n != 4 {
		t.Errorf("%d reports, want no repeat within the hour", n)
	}
	h.clock.Advance(erasure.DefaultReportEvery)
	h.run(r)
	if n := len(h.listReports()); n != 5 {
		t.Errorf("%d reports, want the last one again after an hour", n)
	}
}

func crashAfter(classes []erasure.Class, limit int, crash error) []erasure.Class {
	classes = slices.Clone(classes)
	batches := 0
	for i, class := range classes {
		if class.Erase == nil {
			continue
		}
		classes[i].Erase = func(ctx context.Context, size int) (int64, error) {
			if batches++; batches > limit {
				return 0, crash
			}
			return class.Erase(ctx, size)
		}
	}
	return classes
}

// TestAnErasureThatStopsHalfwayGoesOn stops the runner after every few batches, as a crash would, and starts another.
func TestAnErasureThatStopsHalfwayGoesOn(t *testing.T) {
	h := newErasureHarness(t)
	h.run(h.newRunner(nil))
	h.clock.Advance(erasure.MinSimulatedFor)
	h.orders.setMode(tenancy.ErasureErase)
	crash := errors.New("crash")
	crashes := 0
	for ; ; crashes++ {
		err := h.newRunner(func(c *erasure.Config) { c.Classes = crashAfter(c.Classes, 6, crash) }).RunOnce(t.Context())
		if err == nil {
			break
		}
		if !errors.Is(err, crash) || crashes > 50 {
			t.Fatalf("after %d crashes: %v", crashes, err)
		}
	}
	if crashes < 3 {
		t.Fatalf("only %d crashes, so the test proves little", crashes)
	}
	if got := h.last(); got.Result != erasure.Done || !slices.Equal(got.Classes, wantErased) {
		t.Fatalf("report after %d crashes = %+v", crashes, got)
	}
	h.checkErased()
	h.checkOtherIntact()
}

func TestNothingIsErasedOnAnOrderThatCannotBeTrusted(t *testing.T) {
	otherID := ids.NewV7()
	for name, c := range map[string]struct {
		change  func(h *erasureHarness)
		wantErr string
		blocker string
	}{
		"never simulated":        {func(*erasureHarness) {}, "", "not_simulated_for_72_hours"},
		"simulated a moment ago": {func(h *erasureHarness) { h.simulateFor(erasure.MinSimulatedFor - time.Second) }, "", "not_simulated_for_72_hours"},
		"another order simulated": {func(h *erasureHarness) {
			h.simulateFor(erasure.MinSimulatedFor)
			h.orders.list[0].ID = otherID
		}, "", "not_simulated_for_72_hours"},
		"tenant not closed": {func(h *erasureHarness) {
			h.simulateFor(erasure.MinSimulatedFor)
			h.orders.list[0].Tenant.Status = tenancy.StatusSuspended
		}, "not closed", ""},
		"the platform": {func(h *erasureHarness) {
			h.simulateFor(erasure.MinSimulatedFor)
			h.platform.ID = h.erased.ID
		}, "is the platform", ""},
		"the order of another tenant": {func(h *erasureHarness) {
			h.simulateFor(erasure.MinSimulatedFor)
			h.orders.list[0].Tenant.ID = h.other.ID
		}, "take the lease", ""},
		"stale registry": {func(h *erasureHarness) {
			h.simulateFor(erasure.MinSimulatedFor)
			h.orders.stale = true
		}, "stale", ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := newErasureHarness(t)
			before := h.dump(h.erased)
			c.change(h)
			h.orders.setMode(tenancy.ErasureErase)
			err := h.newRunner(nil).RunOnce(t.Context())
			if c.wantErr == "" && err != nil || c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
				t.Errorf("err = %v, want %q", err, c.wantErr)
			}
			if c.blocker != "" {
				if got := h.last(); got.Result != erasure.Blocked || got.Blockers[0].Reason != c.blocker {
					t.Errorf("report = %+v", got)
				}
			}
			h.checkSame(h.erased, before)
			h.checkOtherIntact()
		})
	}
}

func (h *erasureHarness) simulateFor(d time.Duration) {
	h.t.Helper()
	h.orders.setMode(tenancy.ErasureSimulate)
	h.run(h.newRunner(nil))
	h.clock.Advance(d)
}

// TestAnUnpublishedEventHoldsTheOutboxAndNothingElse: the other classes go, and the erasure ends by itself once the
// event is published.
func TestAnUnpublishedEventHoldsTheOutboxAndNothingElse(t *testing.T) {
	h := newErasureHarness(t)
	h.simulateFor(erasure.MinSimulatedFor)
	h.exec(h.erased, `UPDATE outbox SET published_at = NULL, attempts = 20`)
	r := h.newRunner(nil)
	h.orders.setMode(tenancy.ErasureDrain)
	h.run(r)
	want := []erasure.Blocker{{Class: "outbox", Reason: "unpublished_events"}}
	if got := h.last(); got.Result != erasure.Blocked || !slices.Equal(got.Blockers, want) {
		t.Fatalf("drain = %+v", got)
	}
	h.orders.setMode(tenancy.ErasureErase)
	h.run(r)
	got := h.last()
	if got.Result != erasure.Blocked || !slices.Equal(got.Blockers, want) || got.Classes[0].Remaining != 0 || got.Classes[4].Remaining != 1 {
		t.Fatalf("erasure = %+v", got)
	}
	h.exec(h.erased, `UPDATE outbox SET published_at = now()`)
	h.run(r)
	if h.last().Result != erasure.Blocked {
		t.Error("tried again before RetryEvery")
	}
	h.clock.Advance(erasure.DefaultRetryEvery)
	h.run(r)
	if got := h.last(); got.Result != erasure.Done || !slices.Equal(got.Classes, wantErased) {
		t.Fatalf("after the event was published = %+v", got)
	}
	h.checkOtherIntact()
}

func TestAPauseStopsTheNextBatch(t *testing.T) {
	h := newErasureHarness(t)
	h.simulateFor(erasure.MinSimulatedFor)
	h.orders.setMode(tenancy.ErasureErase)
	r := h.newRunner(func(c *erasure.Config) {
		c.Classes = slices.Clone(c.Classes)
		erase := c.Classes[0].Erase
		c.Classes[0].Erase = func(ctx context.Context, limit int) (int64, error) {
			deleted, err := erase(ctx, limit)
			h.orders.setMode(tenancy.ErasurePaused)
			return deleted, err
		}
	})
	h.run(r)
	h.run(r)
	got := h.last()
	if got.Mode != tenancy.ErasurePaused || got.Result != erasure.Done || got.Classes[0] != (erasure.ClassReport{Name: "family", Found: 120, Deleted: 7, Remaining: 113}) {
		t.Fatalf("paused = %+v, want one batch deleted", got)
	}
}

func TestTheSecondCountFindsWhatCameBack(t *testing.T) {
	h := newErasureHarness(t)
	h.simulateFor(erasure.MinSimulatedFor)
	h.orders.setMode(tenancy.ErasureErase)
	r := h.newRunner(nil)
	h.run(r)
	h.exec(h.erased, `INSERT INTO inbox (tenant_id, consumer, event_id) VALUES ($1, 'c', uuidv7())`, h.erased.ID)
	h.orders.setMode(tenancy.ErasureVerify)
	h.run(r)
	if got := h.last(); got.Result != erasure.Blocked || !slices.Equal(got.Blockers, []erasure.Blocker{{Class: "inbox", Reason: "rows_remaining"}}) {
		t.Fatalf("second count = %+v", got)
	}
}

// TestOnlyOneReplicaErases runs many replicas at once: no delete overlaps another, and the total is right.
func TestOnlyOneReplicaErases(t *testing.T) {
	h := newErasureHarness(t)
	h.simulateFor(erasure.MinSimulatedFor)
	h.orders.setMode(tenancy.ErasureErase)
	var mu sync.Mutex
	var overlapped bool
	watched := func(c *erasure.Config) {
		c.Classes = slices.Clone(c.Classes)
		erase := c.Classes[0].Erase
		c.Classes[0].Erase = func(ctx context.Context, limit int) (int64, error) {
			if !mu.TryLock() {
				overlapped = true
				return 0, errors.New("overlap")
			}
			defer mu.Unlock()
			time.Sleep(2 * time.Millisecond)
			return erase(ctx, limit)
		}
	}
	var wg sync.WaitGroup
	for range 6 {
		r := h.newRunner(watched)
		wg.Go(func() {
			if err := r.RunOnce(context.Background()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if overlapped {
		t.Error("two replicas erased at once")
	}
	if got := h.last(); got.Result != erasure.Done || !slices.Equal(got.Classes, wantErased) {
		t.Fatalf("report = %+v", got)
	}
	h.checkOtherIntact()
}

// TestTheReportLeavesThroughThePlatform: the outbox of the erased tenant is gone, and Kanri still hears.
func TestTheReportLeavesThroughThePlatform(t *testing.T) {
	h := newErasureHarness(t)
	createTopic(t, erasure.BuildTopic("kura"), 1)
	h.run(h.newRunner(nil))
	if err := newRelay(t, h.platform, newProducer(t)).RelayPending(t.Context()); err != nil {
		t.Fatal(err)
	}
	var published bool
	var headers json.RawMessage
	err := admin.QueryRow(t.Context(), "SELECT published_at IS NOT NULL, headers FROM "+sharedSchema+".outbox WHERE tenant_id = $1", h.platform.ID).Scan(&published, &headers)
	if err != nil || !published || !strings.Contains(string(headers), "kura") {
		t.Fatalf("published = %v, headers = %s, %v", published, headers, err)
	}
}

func TestEveryTableOfATenantHasAClass(t *testing.T) {
	h := newErasureHarness(t)
	schemas := []string{sharedSchema}
	if err := erasure.CheckTables(t.Context(), admin, schemas, h.classes); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		classes []erasure.Class
		want    string
	}{
		"forgotten table": {h.classes[1:], "children has no class"},
		"two classes":     {append(slices.Clone(h.classes), erasure.EraseTables(database, "again", "books")), "is in the classes books, again"},
		"missing table":   {append(slices.Clone(h.classes), erasure.EraseTables(database, "ghost", "ghosts")), "ghosts, which has no tenant_id or does not exist"},
	} {
		if err := erasure.CheckTables(t.Context(), admin, schemas, c.classes); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	if err := erasure.CheckTables(t.Context(), admin, []string{"nowhere"}, nil); err == nil {
		t.Error("a schema with no table passed")
	}
}
