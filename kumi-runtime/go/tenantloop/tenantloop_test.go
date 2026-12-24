package tenantloop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

type fakeTenants struct {
	mu   sync.Mutex
	list []tenancy.Tenant
}

func (f *fakeTenants) ListTenants() []tenancy.Tenant {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]tenancy.Tenant(nil), f.list...)
}

func (f *fakeTenants) set(tenants ...tenancy.Tenant) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list = tenants
}

type runLog struct {
	mu   sync.Mutex
	runs map[string]int
}

func (l *runLog) add(ctx context.Context, loop string) {
	tenant, _ := tenancy.FromContext(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.runs == nil {
		l.runs = map[string]int{}
	}
	l.runs[loop+tenant.ID.String()]++
}

func (l *runLog) count(loop string, tenant tenancy.Tenant) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.runs[loop+tenant.ID.String()]
}

func (l *runLog) loop(name string, every Every) Loop {
	return Loop{Name: name, Every: every, Build: Shared(func(ctx context.Context) error { l.add(ctx, name); return nil })}
}

func newTenant() tenancy.Tenant {
	return tenancy.Tenant{ID: ids.NewV7(), Kind: tenancy.KindSaaS, Status: tenancy.StatusActive}
}

func withErasure(tenant tenancy.Tenant, mode tenancy.ErasureMode) tenancy.Tenant {
	tenant.Status, tenant.Erasure = tenancy.StatusClosed, mode
	return tenant
}

// start runs a supervisor inside a synctest bubble, where time only moves when every loop is waiting.
func start(t *testing.T, cfg Config) context.CancelFunc {
	t.Helper()
	if cfg.WaitLoaded == nil {
		cfg.WaitLoaded = func(context.Context) error { return nil }
	}
	cfg.Name, cfg.Scan, cfg.Spread, cfg.Logger = "loops", time.Second, time.Nanosecond, slog.New(slog.DiscardHandler)
	supervisor, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- supervisor.Run(ctx) }()
	stop := sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	return stop
}

func pass(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func TestATenantRunsFromWhenItShowsUpUntilItLeaves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log runLog
		first, later := newTenant(), newTenant()
		tenants := &fakeTenants{list: []tenancy.Tenant{first}}
		stop := start(t, Config{Tenants: tenants, Loops: []Loop{log.loop("relay", Every{Serving: time.Second})}})
		pass(3500 * time.Millisecond)
		if got := log.count("relay", first); got != 4 {
			t.Fatalf("runs in 3.5 s = %d, want one at once and one a second", got)
		}
		tenants.set(first, later)
		pass(5 * time.Second)
		if log.count("relay", later) == 0 {
			t.Fatal("a tenant that showed up later has no loop")
		}
		tenants.set(later)
		pass(2 * time.Second)
		left := log.count("relay", first)
		pass(time.Minute)
		if got := log.count("relay", first); got != left {
			t.Errorf("%d runs after the tenant left", got-left)
		}
		tenants.set(first, later)
		pass(5 * time.Second)
		if log.count("relay", first) == left {
			t.Error("a tenant that came back has no loop")
		}
		stop()
	})
}

func TestTheLoopsFollowTheModeOfTheTenant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log runLog
		var on atomic.Bool
		on.Store(true)
		tenant := newTenant()
		tenants := &fakeTenants{list: []tenancy.Tenant{tenant}}
		loops := []Loop{
			log.loop("dispatch", Every{Serving: time.Second}),
			log.loop("relay", Every{Serving: time.Second, Idle: time.Hour, Draining: time.Second}),
			log.loop("archive", Every{Serving: time.Second, Draining: time.Second, Erasing: time.Second}),
		}
		stop := start(t, Config{Tenants: tenants, Loops: loops, IsOn: func(ids.UUID) bool { return on.Load() }})

		check := func(step string, want map[string]bool) {
			t.Helper()
			pass(5 * time.Second)
			before := map[string]int{}
			for name := range want {
				before[name] = log.count(name, tenant)
			}
			pass(10 * time.Second)
			for name, runs := range want {
				if got := log.count(name, tenant) > before[name]; got != runs {
					t.Errorf("%s: %s runs = %v, want %v", step, name, got, runs)
				}
			}
		}
		erase := func(mode tenancy.ErasureMode) { tenants.set(withErasure(tenant, mode)) }

		check("serving", map[string]bool{"dispatch": true, "relay": true, "archive": true})
		erase(tenancy.ErasureSimulate)
		check("simulating", map[string]bool{"dispatch": true, "relay": true, "archive": true})
		on.Store(false)
		relayed := log.count("relay", tenant)
		check("idle", map[string]bool{"dispatch": false, "relay": false, "archive": false})
		if log.count("relay", tenant) == relayed {
			t.Error("an hourly loop waited its first hour")
		}
		erase(tenancy.ErasureDrain)
		check("draining with the extension off", map[string]bool{"dispatch": false, "relay": true, "archive": true})
		for _, mode := range []tenancy.ErasureMode{tenancy.ErasureErase, tenancy.ErasurePaused, tenancy.ErasureVerify} {
			erase(mode)
			check(string(mode), map[string]bool{"dispatch": false, "relay": false, "archive": true})
		}
		on.Store(true)
		tenants.set(tenant)
		check("reopened", map[string]bool{"dispatch": true, "relay": true, "archive": true})
		stop()
	})
}

// TestAChangeOfModeLetsTheIterationEnd: a send in progress is not cut, and the loops of the next mode wait for it.
func TestAChangeOfModeLetsTheIterationEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var on, sent, interrupted, early atomic.Bool
		on.Store(true)
		send := func(ctx context.Context) error {
			time.Sleep(time.Minute)
			interrupted.Store(ctx.Err() != nil)
			sent.Store(true)
			return nil
		}
		idle := func(context.Context) error { early.Store(!sent.Load()); return nil }
		stop := start(t, Config{Tenants: &fakeTenants{list: []tenancy.Tenant{newTenant()}}, IsOn: func(ids.UUID) bool { return on.Load() }, Loops: []Loop{
			{Name: "send", Every: Every{Serving: time.Hour}, Build: Shared(send)}, {Name: "end", Every: Every{Idle: time.Hour}, Build: Shared(idle)},
		}})
		pass(time.Second)
		on.Store(false)
		pass(2 * time.Minute)
		if !sent.Load() || interrupted.Load() || early.Load() {
			t.Errorf("sent = %v, interrupted = %v, idle loop before the end = %v", sent.Load(), interrupted.Load(), early.Load())
		}
		stop()
	})
}

func TestLeavingIdleOrTheRegistryCutsTheIteration(t *testing.T) {
	for name, change := range map[string]func(on *atomic.Bool, tenants *fakeTenants){
		"turned on": func(on *atomic.Bool, _ *fakeTenants) { on.Store(true) },
		"left":      func(_ *atomic.Bool, tenants *fakeTenants) { tenants.set() },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var on, cut atomic.Bool
				tenants := &fakeTenants{list: []tenancy.Tenant{newTenant()}}
				wait := func(ctx context.Context) error { <-ctx.Done(); cut.Store(true); return ctx.Err() }
				stop := start(t, Config{Tenants: tenants, IsOn: func(ids.UUID) bool { return on.Load() },
					Loops: []Loop{{Name: "catch-up", Every: Every{Idle: time.Hour}, Build: Shared(wait)}}})
				pass(time.Second)
				change(&on, tenants)
				pass(2 * time.Second)
				if !cut.Load() {
					t.Error("the iteration was not cut")
				}
				stop()
			})
		})
	}
}

// TestATenantThatComesBackWaitsForItsOldLoops: two iterations of a loop never run at once for one tenant.
func TestATenantThatComesBackWaitsForItsOldLoops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var active, most atomic.Int32
		slow := func(context.Context) error {
			most.Store(max(most.Load(), active.Add(1)))
			time.Sleep(time.Minute)
			active.Add(-1)
			return nil
		}
		tenant := newTenant()
		tenants := &fakeTenants{list: []tenancy.Tenant{tenant}}
		stop := start(t, Config{Tenants: tenants, Loops: []Loop{{Name: "slow", Every: Every{Serving: time.Second}, Build: Shared(slow)}}})
		pass(time.Second)
		tenants.set()
		pass(2 * time.Second)
		tenants.set(tenant)
		pass(5 * time.Minute)
		if most.Load() != 1 {
			t.Errorf("%d iterations at once", most.Load())
		}
		stop()
	})
}

func TestAFailureNeitherStopsTheLoopNorTheOtherTenants(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log runLog
		broken, late, healthy := newTenant(), newTenant(), newTenant()
		var attempts int
		stop := start(t, Config{Tenants: &fakeTenants{list: []tenancy.Tenant{broken, late, healthy}}, Loops: []Loop{{
			Name: "relay", Every: Every{Serving: time.Second},
			Build: func(tenant tenancy.Tenant) (func(context.Context) error, error) {
				if tenant.ID == late.ID {
					if attempts++; attempts < 3 {
						return nil, errors.New("not ready")
					}
				}
				return func(ctx context.Context) error { log.add(ctx, "relay"); return errors.New("down") }, nil
			},
		}}})
		pass(10 * time.Second)
		for name, tenant := range map[string]tenancy.Tenant{"broken": broken, "late": late, "healthy": healthy} {
			if log.count("relay", tenant) < 5 {
				t.Errorf("%s tenant ran %d times", name, log.count("relay", tenant))
			}
		}
		if attempts != 3 {
			t.Errorf("built %d times, want to stop once it works", attempts)
		}
		stop()
	})
}

func TestServesLeavesTenantsOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log runLog
		saas, platform := newTenant(), newTenant()
		platform.Kind = tenancy.KindPlatform
		stop := start(t, Config{Tenants: &fakeTenants{list: []tenancy.Tenant{saas, platform}},
			Serves: func(tenant tenancy.Tenant) bool { return tenant.Kind == tenancy.KindSaaS },
			Loops:  []Loop{log.loop("relay", Every{Serving: time.Second})}})
		pass(5 * time.Second)
		if log.count("relay", saas) == 0 || log.count("relay", platform) != 0 {
			t.Errorf("saas ran %d times, platform %d", log.count("relay", saas), log.count("relay", platform))
		}
		stop()
	})
}

func TestNothingRunsBeforeTheRegistryLoads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log runLog
		tenant := newTenant()
		loaded := make(chan struct{})
		stop := start(t, Config{Tenants: &fakeTenants{list: []tenancy.Tenant{tenant}}, Loops: []Loop{log.loop("relay", Every{Serving: time.Second})},
			WaitLoaded: func(ctx context.Context) error {
				select {
				case <-loaded:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}})
		pass(time.Minute)
		if got := log.count("relay", tenant); got != 0 {
			t.Fatalf("%d runs before the registry loaded", got)
		}
		close(loaded)
		pass(2 * time.Second)
		if log.count("relay", tenant) == 0 {
			t.Error("no run after the registry loaded")
		}
		stop()
	})
}

func TestTheFirstRunsAreSpread(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		began := time.Now()
		var mu sync.Mutex
		delays := map[time.Duration]bool{}
		record := func(context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			delays[time.Since(began)] = true
			return nil
		}
		tenants := &fakeTenants{}
		for range 50 {
			tenants.list = append(tenants.list, newTenant())
		}
		supervisor, err := New(Config{Name: "loops", Tenants: tenants, WaitLoaded: func(context.Context) error { return nil },
			Loops: []Loop{{Name: "purge", Every: Every{Serving: time.Hour}, Build: Shared(record)}}, Logger: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- supervisor.Run(ctx) }()
		pass(DefaultSpread)
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		if len(delays) < 40 {
			t.Errorf("50 tenants began at only %d instants", len(delays))
		}
	})
}

func TestNewRefusesAConfigThatCannotRun(t *testing.T) {
	run := Shared(func(context.Context) error { return nil })
	good := func() Config {
		return Config{Name: "loops", Tenants: &fakeTenants{}, WaitLoaded: func(context.Context) error { return nil },
			Loops: []Loop{{Name: "relay", Every: Every{Serving: time.Second}, Build: run}}}
	}
	if _, err := New(good()); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Config){
		"no name":        func(c *Config) { c.Name = "" },
		"no tenants":     func(c *Config) { c.Tenants = nil },
		"no wait":        func(c *Config) { c.WaitLoaded = nil },
		"no loop":        func(c *Config) { c.Loops = nil },
		"no build":       func(c *Config) { c.Loops[0].Build = nil },
		"no mode":        func(c *Config) { c.Loops[0].Every = nil },
		"unknown mode":   func(c *Config) { c.Loops[0].Every = Every{"asleep": time.Second} },
		"zero interval":  func(c *Config) { c.Loops[0].Every = Every{Serving: 0} },
		"repeated names": func(c *Config) { c.Loops = append(c.Loops, c.Loops[0]) },
	} {
		cfg := good()
		change(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTheSupervisorSaysInWhichModesEachLoopStops(t *testing.T) {
	loops := []Loop{
		{Name: "dispatch", Every: Every{Serving: time.Second}, Build: Shared(func(context.Context) error { return nil })},
		{Name: "relay", Every: Every{Draining: time.Second, Serving: time.Second, Idle: time.Hour}, Build: Shared(func(context.Context) error { return nil })},
	}
	tests := map[string]struct {
		isOn func(ids.UUID) bool
		want map[string][]any
	}{
		"extension": {func(ids.UUID) bool { return true }, map[string][]any{"dispatch": {"idle", "draining", "erasing"}, "relay": {"erasing"}}},
		"product":   {nil, map[string][]any{"dispatch": {"draining", "erasing"}, "relay": {"erasing"}}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			supervisor, err := New(Config{
				Name: "loops", Tenants: &fakeTenants{}, Loops: loops, IsOn: tc.isOn, Logger: slog.New(slog.NewJSONHandler(&out, nil)),
				WaitLoaded: func(context.Context) error { return nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			want := map[string][]Mode{"dispatch": {Serving}, "relay": {Serving, Idle, Draining}}
			if got := supervisor.ListModes(); !reflect.DeepEqual(got, want) {
				t.Errorf("modes = %v, want %v", got, want)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := supervisor.Run(ctx); err != nil {
				t.Fatal(err)
			}
			stopped := map[string][]any{}
			for line := range bytes.Lines(out.Bytes()) {
				var entry map[string]any
				if err := json.Unmarshal(line, &entry); err != nil {
					t.Fatal(err)
				}
				stopped[entry["loop"].(string)], _ = entry["stopped_in"].([]any)
			}
			if !reflect.DeepEqual(stopped, tc.want) {
				t.Errorf("logged as stopped = %v, want %v", stopped, tc.want)
			}
		})
	}
}
