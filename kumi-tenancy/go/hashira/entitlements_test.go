package hashira

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"
)

func (f *fakeHashira) serveEntitlements(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	f.mu.Lock()
	delay, failWith, cacheControl := f.delay, f.failWith, f.cacheControl
	f.ifNoneMatch = append(f.ifNoneMatch, r.Header.Get("If-None-Match"))
	id, _ := ids.Parse(r.PathValue("tenant_id"))
	tenant, ok := f.tenants[id]
	f.mu.Unlock()
	time.Sleep(delay)
	if failWith != 0 {
		writeProblem(w, failWith)
		return
	}
	if !ok {
		writeProblem(w, http.StatusNotFound)
		return
	}
	etag := `"` + strconv.FormatInt(tenant.Version, 10) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", cacheControl)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	view := tenantsrest.TenantEntitlementsView{TenantId: tenant.Id, Status: tenant.Status, Entitlements: tenant.Entitlements, Version: tenant.Version}
	if err := json.NewEncoder(w).Encode(view); err != nil {
		f.t.Errorf("encode entitlements: %v", err)
	}
}

func newEntitledTenant(version int64, status tenantsrest.TenantStatus, modules ...string) tenantsrest.Tenant {
	t := newTenant("tenant_x", version, status)
	t.Entitlements = tenantsrest.Entitlements{Modules: modules, RateLimit: tenantsrest.RateLimitPlan{Plan: "standard", RequestsPerSecond: 50, Burst: 100}}
	return t
}

func newTestEntitlements(t *testing.T, f *fakeHashira, clk *clock.Fake) *EntitlementsResolver {
	t.Helper()
	r, err := NewEntitlementsResolver(Config{URL: f.server.URL, FailureThreshold: 2, OpenFor: 10 * time.Second}, StaticToken("operator"), WithClock(clk), WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func waitForCalls(t *testing.T, f *fakeHashira, want int64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for f.calls.Load() < want {
		if time.Now().After(deadline) {
			t.Fatalf("calls = %d, want %d", f.calls.Load(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestEntitlementsResolvesAndCaches(t *testing.T) {
	f := newFakeHashira(t)
	tenant := newEntitledTenant(3, tenantsrest.Active, "kura")
	f.put(tenant)
	r := newTestEntitlements(t, f, clock.NewFake(time.Now()))
	for range 3 {
		got, err := r.Resolve(context.Background(), ids.UUID(tenant.Id))
		if err != nil {
			t.Fatal(err)
		}
		if !got.Contracts("kura") || got.Contracts("other") || got.RateLimit != (Plan{Name: "standard", RequestsPerSecond: 50, Burst: 100}) || got.Version != 3 {
			t.Fatalf("entitlements = %+v", got)
		}
	}
	if f.calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", f.calls.Load())
	}
}

func TestEntitlementsServesStaleAndRevalidatesInBackground(t *testing.T) {
	f := newFakeHashira(t)
	tenant := newEntitledTenant(1, tenantsrest.Active, "kura")
	f.put(tenant)
	clk := clock.NewFake(time.Now())
	r := newTestEntitlements(t, f, clk)
	id := ids.UUID(tenant.Id)
	if _, err := r.Resolve(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	f.update(func(f *fakeHashira) { f.delay = 200 * time.Millisecond })
	clk.Advance(2 * time.Minute)
	start := time.Now()
	if _, err := r.Resolve(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("stale lookup waited %v for hashira", elapsed)
	}
	waitForCalls(t, f, 2)
	if got := f.readLastIfNoneMatch(); got != `"1"` {
		t.Fatalf("If-None-Match = %q", got)
	}
}

func TestEntitlementsRejectsUnknownAndSuspendedTenants(t *testing.T) {
	f := newFakeHashira(t)
	suspended := newEntitledTenant(2, tenantsrest.Suspended, "kura")
	f.put(suspended)
	r := newTestEntitlements(t, f, clock.NewFake(time.Now()))
	for name, id := range map[string]ids.UUID{"unknown": ids.NewV7(), "suspended": ids.UUID(suspended.Id)} {
		t.Run(name, func(t *testing.T) {
			_, err := r.Resolve(context.Background(), id)
			if !errs.HasCode(err, errs.TenantNotResolved) {
				t.Fatalf("err = %v, want KUMI-0013", err)
			}
		})
	}
}

func TestEntitlementsEventAppliesAtOnce(t *testing.T) {
	f := newFakeHashira(t)
	tenant := newEntitledTenant(1, tenantsrest.Active, "kura")
	f.put(tenant)
	r := newTestEntitlements(t, f, clock.NewFake(time.Now()))
	id := ids.UUID(tenant.Id)
	if _, err := r.Resolve(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	suspended := newEntitledTenant(2, tenantsrest.Suspended, "kura")
	suspended.Id = tenant.Id
	f.update(func(f *fakeHashira) { f.failWith = http.StatusServiceUnavailable })
	r.ApplyTenant(suspended)
	if _, err := r.Resolve(context.Background(), id); !errs.HasCode(err, errs.TenantNotResolved) {
		t.Fatalf("err = %v, want suspended", err)
	}
	r.ApplyTenant(tenant)
	if _, err := r.Resolve(context.Background(), id); !errs.HasCode(err, errs.TenantNotResolved) {
		t.Fatalf("older event overrode a newer state: %v", err)
	}
}

func TestEntitlementsUnavailableWithoutCache(t *testing.T) {
	f := newFakeHashira(t)
	f.update(func(f *fakeHashira) { f.failWith = http.StatusInternalServerError })
	r := newTestEntitlements(t, f, clock.NewFake(time.Now()))
	for range 3 {
		if _, err := r.Resolve(context.Background(), ids.NewV7()); !errs.HasCode(err, errs.Unavailable) {
			t.Fatalf("err = %v, want KUMI-0015", err)
		}
	}
	if f.calls.Load() != 2 {
		t.Fatalf("calls = %d, want the breaker to open after 2", f.calls.Load())
	}
}

func TestEntitlementsKeepsCacheWhenHashiraFails(t *testing.T) {
	f := newFakeHashira(t)
	tenant := newEntitledTenant(1, tenantsrest.Active, "kura")
	f.put(tenant)
	clk := clock.NewFake(time.Now())
	r := newTestEntitlements(t, f, clk)
	id := ids.UUID(tenant.Id)
	if _, err := r.Resolve(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	f.update(func(f *fakeHashira) { f.failWith = http.StatusInternalServerError })
	r.InvalidateAll()
	if _, err := r.Resolve(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	waitForCalls(t, f, 2)
	r.Invalidate(id)
	if _, err := r.Resolve(context.Background(), id); err != nil {
		t.Fatalf("cached entitlements dropped: %v", err)
	}
}

func TestNewEntitlementsResolverValidates(t *testing.T) {
	if _, err := NewEntitlementsResolver(Config{}, StaticToken("x")); err == nil {
		t.Fatal("want error without URL")
	}
	if _, err := NewEntitlementsResolver(Config{URL: "http://h"}, nil); err == nil {
		t.Fatal("want error without tokens")
	}
}
