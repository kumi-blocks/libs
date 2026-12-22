package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/twmb/franz-go/pkg/kgo"
)

var windowStart = time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)

type extensionSuite struct {
	Name       string         `yaml:"name"`
	Products   map[string]any `yaml:"products"`
	Extensions map[string]any `yaml:"extensions"`
	Extension  string         `yaml:"extension"`
	Cases      []struct {
		Name     string `yaml:"name"`
		At       string `yaml:"at"`
		Admits   bool   `yaml:"admits"`
		Gate     string `yaml:"gate"`
		ReadGate string `yaml:"read_gate"`
	} `yaml:"cases"`
}

func (s extensionSuite) buildRecord(t *testing.T) Record {
	t.Helper()
	fields := map[string]any{"tenant_id": ids.NewV7().String(), "version": 1, "status": "active", "products": s.Products}
	if s.Extensions != nil {
		fields["extensions"] = s.Extensions
	}
	return mustRecord(t, fields)
}

func TestConformanceExtensions(t *testing.T) {
	for _, suite := range loadConformance(t).Extensions {
		r := New()
		rec := suite.buildRecord(t)
		r.Apply(rec)
		for _, c := range suite.Cases {
			t.Run(suite.Name+"/"+c.Name, func(t *testing.T) {
				at, err := time.Parse(time.RFC3339Nano, c.At)
				if err != nil {
					t.Fatal(err)
				}
				if got := r.Admits(rec.TenantID, suite.Extension, at); got != c.Admits {
					t.Errorf("admits = %v, want %v", got, c.Admits)
				}
				if got := rec.IsExtensionOn(suite.Extension, at); got != (c.Gate == "") {
					t.Errorf("on = %v", got)
				}
				now := WithGateClock(clock.NewFake(at))
				checkGate(t, rec.TenantID, c.Gate)(NewExtensionGate(r, suite.Extension, now))
				checkGate(t, rec.TenantID, c.ReadGate)(NewExtensionReadGate(r, suite.Extension, now))
			})
		}
	}
}

func checkGate(t *testing.T, id ids.UUID, code string) func(*Gate, error) {
	return func(gate *Gate, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		tenant, err := gate.Resolve(context.Background(), id)
		if code == "" {
			if err != nil || tenant.ID != id || tenant.Kind != tenancy.KindSaaS || tenant.Entitlement == nil {
				t.Errorf("gate = %+v, %v, want the tenant", tenant, err)
			}
			return
		}
		if def, ok := errs.Lookup(errs.Code(code)); !ok || !errs.HasCode(err, def) {
			t.Errorf("gate = %v, want %s", err, code)
		}
	}
}

func buildSwitched(id ids.UUID) Record {
	end := windowStart.Add(time.Hour)
	return Record{TenantID: id, Version: 1, Status: tenancy.StatusActive, Extensions: map[string]Extension{
		"nagare": {Rate: &tenancy.Rate{RPS: 5, Burst: 10}, ResourceLimits: map[string]int64{"subscriptions": 3}, Windows: []Window{{From: windowStart, To: &end}}},
	}}
}

func TestExtensionGatesKeepTheOtherRulesAndTheLimits(t *testing.T) {
	r := New()
	active, suspended := buildSwitched(ids.NewV7()), buildSwitched(ids.NewV7())
	suspended.Status = tenancy.StatusSuspended
	r.Apply(active)
	r.Apply(suspended)
	on, off := WithGateClock(clock.NewFake(windowStart)), WithGateClock(clock.NewFake(windowStart.Add(time.Hour)))
	for name, build := range map[string]func() (*Gate, error){
		"on":             func() (*Gate, error) { return NewExtensionGate(r, "nagare", on) },
		"read while off": func() (*Gate, error) { return NewExtensionReadGate(r, "nagare", off) },
	} {
		gate, err := build()
		if err != nil {
			t.Fatal(err)
		}
		tenant, err := gate.Resolve(context.Background(), active.TenantID)
		if err != nil || tenant.Entitlement.Rate.RPS != 5 || tenant.Entitlement.ResourceLimits["subscriptions"] != 3 {
			t.Errorf("%s: tenant = %+v, %v", name, tenant, err)
		}
		for _, id := range []ids.UUID{suspended.TenantID, ids.NewV7()} {
			if _, err := gate.Resolve(context.Background(), id); !errs.HasCode(err, errs.TenantNotResolved) {
				t.Errorf("%s: error = %v, want KUMI-0013", name, err)
			}
		}
	}
	if _, err := NewExtensionGate(r, ""); err == nil {
		t.Error("gate without an extension")
	}
	if _, err := NewExtensionReadGate(nil, "nagare"); err == nil {
		t.Error("gate without a registry")
	}
}

func TestAdmitsInDoubt(t *testing.T) {
	r := New()
	rec := buildSwitched(ids.NewV7())
	r.Apply(rec)
	outside := windowStart.Add(-time.Hour)
	if r.Admits(rec.TenantID, "nagare", outside) {
		t.Fatal("an event outside the window went in")
	}
	if !r.Admits(ids.NewV7(), "nagare", outside) || !r.Admits(ids.Nil, "nagare", outside) {
		t.Error("unknown tenant refused")
	}
	if !r.Admits(rec.TenantID, "nagare", time.Time{}) {
		t.Error("event without a time refused")
	}
}

func TestFindWindowIsTheOneOfTheEvent(t *testing.T) {
	first, second := windowStart.Add(time.Hour), windowStart.Add(2*time.Hour)
	e := Extension{Windows: []Window{{From: windowStart, To: &first}, {From: second}}}
	if w, ok := e.FindWindow(windowStart.Add(time.Minute)); !ok || !w.From.Equal(windowStart) {
		t.Errorf("window = %+v, %v", w, ok)
	}
	if w, ok := e.FindWindow(second.Add(24 * time.Hour)); !ok || !w.From.Equal(second) {
		t.Errorf("window = %+v, %v", w, ok)
	}
	if _, ok := e.FindWindow(first); ok {
		t.Error("the gap has a window")
	}
}

func TestKindReachesTheRecordAndTheTenants(t *testing.T) {
	r := New()
	for _, kind := range []string{"", "saas", "byoc", "platform"} {
		fields := map[string]any{"tenant_id": ids.NewV7().String(), "version": 1, "status": "active", "products": map[string]any{}}
		want := tenancy.KindSaaS
		if kind != "" {
			fields["kind"], want = kind, tenancy.Kind(kind)
		}
		rec := mustRecord(t, fields)
		r.Apply(rec)
		if rec.Kind != want {
			t.Errorf("kind %q = %q", kind, rec.Kind)
		}
	}
	kinds := map[tenancy.Kind]int{}
	for _, tenant := range r.ListTenants() {
		kinds[tenant.Kind]++
	}
	if kinds[tenancy.KindSaaS] != 2 || kinds[tenancy.KindBYOC] != 1 || kinds[tenancy.KindPlatform] != 1 {
		t.Fatalf("kinds = %v", kinds)
	}
}

func TestAnEmptyExtensionsBlockSurvivesTheWire(t *testing.T) {
	raw, err := json.Marshal(Record{TenantID: ids.NewV7(), Version: 1, Status: tenancy.StatusActive, Extensions: map[string]Extension{}})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := ParseRecord(raw)
	if err != nil || rec.Extensions == nil {
		t.Fatalf("record %s = %+v, %v: an empty block became a record without one", raw, rec, err)
	}
}

type feedHarness struct {
	t        *testing.T
	clock    *clock.Fake
	registry *Registry
	feed     *KafkaFeed
	logs     *bytes.Buffer
}

func newOfflineFeed(t *testing.T) *feedHarness {
	t.Helper()
	h := &feedHarness{t: t, clock: clock.NewFake(windowStart.Add(24 * time.Hour)), registry: New(), logs: &bytes.Buffer{}}
	feed, err := NewKafkaFeed(KafkaConfig{
		Brokers: []string{"localhost:1"}, StaleAfter: 90 * time.Second, Clock: h.clock, Logger: slog.New(slog.NewTextHandler(h.logs, nil)),
	}, h.registry)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(feed.client.Close)
	h.feed = feed
	return h
}

func (h *feedHarness) checkpoint(publishedAt time.Time) {
	h.t.Helper()
	count, digest := h.registry.ReadDigest()
	raw, err := json.Marshal(Checkpoint{PublishedAt: publishedAt, Tenants: count, Digest: FormatDigest(digest)})
	if err != nil {
		h.t.Fatal(err)
	}
	h.feed.handleRecord(context.Background(), &kgo.Record{Key: []byte(CheckpointKey), Value: raw})
}

func TestTheAgeOfTheRegistryCountsFromThePublicationOfTheHeartbeat(t *testing.T) {
	h := newOfflineFeed(t)
	rec := buildSwitched(ids.NewV7())
	h.registry.Apply(rec)
	refuses := func() bool { return !h.registry.Admits(rec.TenantID, "nagare", h.clock.Now()) }

	if refuses() {
		t.Fatal("refused by a registry no heartbeat confirmed")
	}
	h.checkpoint(h.clock.Now().Add(-10 * time.Minute))
	if refuses() {
		t.Fatal("refused by a consumer that reads old heartbeats")
	}
	if age := h.feed.fresh.readAge(); age != 10*time.Minute {
		t.Fatalf("age = %s, want the one of the publication", age)
	}
	h.checkpoint(h.clock.Now().Add(-time.Second))
	if !refuses() {
		t.Fatal("a fresh registry did not refuse")
	}
	h.checkpoint(h.clock.Now().Add(-10 * time.Minute))
	if !refuses() {
		t.Fatal("an older heartbeat made the registry older")
	}
	h.clock.Advance(90 * time.Second)
	if refuses() {
		t.Fatal("refused by a stale registry")
	}
	gate, err := NewExtensionGate(h.registry, "nagare", WithGateClock(h.clock))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Resolve(context.Background(), rec.TenantID); !errs.HasCode(err, errs.ExtensionDisabled) {
		t.Fatalf("the gate of a stale registry left the last known state: %v", err)
	}
}

func TestAnOldHeartbeatDoesNotEndTheStaleWarning(t *testing.T) {
	h := newOfflineFeed(t)
	h.clock.Advance(2 * time.Minute)
	h.feed.fresh.checkStale()
	h.checkpoint(h.clock.Now().Add(-5 * time.Minute))
	if bytes.Contains(h.logs.Bytes(), []byte("fresh again")) {
		t.Fatalf("logs = %s", h.logs)
	}
	h.checkpoint(h.clock.Now())
	if !bytes.Contains(h.logs.Bytes(), []byte("fresh again")) {
		t.Fatalf("logs = %s", h.logs)
	}
}

func TestWaitLoadedBlocksUntilTheEndOfTheFirstLoad(t *testing.T) {
	h := newOfflineFeed(t)
	h.feed.end = 2
	loaded := make(chan error, 1)
	go func() { loaded <- h.feed.WaitLoaded(context.Background()) }()

	h.feed.markRead(context.Background(), 0)
	select {
	case err := <-loaded:
		t.Fatalf("loaded after 1 of 2 records: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	h.feed.markRead(context.Background(), 1)
	h.feed.markRead(context.Background(), 2)
	if err := <-loaded; err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := newOfflineFeed(t).feed.WaitLoaded(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled wait = %v", err)
	}
}

func TestFileVerifierSeesTheExactBytesAtTheStartAndOnReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenants.json")
	good := buildTenantsFile("active", 1) + "\n"
	writeFile(t, path, good)
	accepted := good
	refused := errors.New("other bytes")
	verify := func(_ context.Context, raw []byte) error {
		if string(raw) != accepted {
			return refused
		}
		return nil
	}
	r, now := New(), clock.NewFake(windowStart)
	cfg := FileConfig{Path: path, ReloadEvery: time.Minute, StaleAfter: 90 * time.Second, Verify: verify, Clock: now}
	feed, err := NewFileFeed(cfg, r)
	if err != nil {
		t.Fatal(err)
	}
	if err := feed.WaitLoaded(context.Background()); err != nil {
		t.Fatal(err)
	}

	writeFile(t, path, buildTenantsFile("suspended", 2)+"\n")
	now.Advance(time.Minute)
	if err := feed.Reload(context.Background()); !errors.Is(err, refused) {
		t.Fatalf("reload = %v", err)
	}
	if rec, _ := r.Lookup(parseTenantID(t, byocTenant)); rec.Version != 1 || feed.fresh.readAge() != time.Minute {
		t.Fatalf("record = %+v, age = %s: want the last good file getting older", rec, feed.fresh.readAge())
	}
	accepted = buildTenantsFile("suspended", 2) + "\n"
	if err := feed.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rec, _ := r.Lookup(parseTenantID(t, byocTenant)); rec.Version != 2 || feed.fresh.readAge() != 0 {
		t.Fatalf("record = %+v", rec)
	}

	writeFile(t, path, accepted+" ")
	config := Config{Feed: FeedFile, File: path}
	if _, err := NewFeed(config, New(), nil, slog.New(slog.DiscardHandler), WithFileVerifier(verify)); !errors.Is(err, refused) {
		t.Fatalf("start with one more space = %v", err)
	}
	if _, err := NewFeed(config, New(), nil, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("start without a verifier = %v", err)
	}
}
