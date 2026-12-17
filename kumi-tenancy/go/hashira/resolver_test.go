package hashira

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"
)

var epoch = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

func mustResolve(t *testing.T, r *Resolver, id tenantsrest.Id) {
	t.Helper()
	if _, err := r.Resolve(context.Background(), ids.UUID(id)); err != nil {
		t.Fatalf("resolve: %v", err)
	}
}

func assertCode(t *testing.T, err error, def errs.Definition, detail string) {
	t.Helper()
	e, ok := errs.As(err)
	if !ok || e.Code() != def.Code {
		t.Fatalf("error = %v, want %s", err, def.Code)
	}
	if detail != "" && e.Detail() != detail {
		t.Fatalf("detail = %q, want %q", e.Detail(), detail)
	}
}

func TestResolveReturnsThePlacementOfTheBlock(t *testing.T) {
	f := newFakeHashira(t)
	acme := newTenant("tenant_acme", 1, tenantsrest.Active)
	f.put(acme)
	r := newTestResolver(t, f, clock.NewFake(epoch), nil)

	got, err := r.Resolve(context.Background(), ids.UUID(acme.Id))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != ids.UUID(acme.Id) || got.Resources.Schema != "tenant_acme" || got.Resources.TopicPrefix != "tenant_acme." ||
		got.Resources.Database != "kumi" || got.Resources.Bucket != "kumi-tenant_acme" {
		t.Fatalf("tenant = %+v", got)
	}
	if token := f.tokens[0]; token != "operator" {
		t.Fatalf("token = %q", token)
	}
}

func TestResolveServesFromCacheUntilMaxAge(t *testing.T) {
	f := newFakeHashira(t)
	acme := newTenant("tenant_acme", 1, tenantsrest.Active)
	f.put(acme)
	clk := clock.NewFake(epoch)
	r := newTestResolver(t, f, clk, nil)

	mustResolve(t, r, acme.Id)
	clk.Advance(59 * time.Second)
	mustResolve(t, r, acme.Id)
	if calls := f.calls.Load(); calls != 1 {
		t.Fatalf("calls = %d, want 1 (cache hit)", calls)
	}

	clk.Advance(2 * time.Second)
	mustResolve(t, r, acme.Id)
	if calls := f.calls.Load(); calls != 2 {
		t.Fatalf("calls = %d, want 2 (revalidation)", calls)
	}
	if inm := f.readLastIfNoneMatch(); inm != `"1"` {
		t.Fatalf("If-None-Match = %q, want \"1\"", inm)
	}
	mustResolve(t, r, acme.Id)
	if calls := f.calls.Load(); calls != 2 {
		t.Fatalf("calls = %d, want 2 (304 refreshed the max-age)", calls)
	}
}

func TestRevalidationPicksUpANewVersion(t *testing.T) {
	f := newFakeHashira(t)
	acme := newTenant("tenant_acme", 1, tenantsrest.Active)
	f.put(acme)
	clk := clock.NewFake(epoch)
	r := newTestResolver(t, f, clk, nil)
	mustResolve(t, r, acme.Id)

	acme.Version = 2
	acme.Status = tenantsrest.Suspended
	f.put(acme)
	clk.Advance(61 * time.Second)

	_, err := r.Resolve(context.Background(), ids.UUID(acme.Id))
	assertCode(t, err, errs.TenantNotResolved, "tenant is suspended")
}

func TestCacheControlDecidesTheTTL(t *testing.T) {
	cases := []struct {
		name         string
		cacheControl string
		after        time.Duration
		wantCalls    int64
	}{
		{"no-store fetches every time", "no-store", 0, 2},
		{"no-cache fetches every time", "private, no-cache", 0, 2},
		{"missing header uses the default ttl", "", 59 * time.Second, 1},
		{"missing header expires after the default ttl", "", 61 * time.Second, 2},
		{"short max-age", "max-age=5", 6 * time.Second, 2},
		{"invalid max-age uses the default ttl", "max-age=soon", 30 * time.Second, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeHashira(t)
			f.update(func(f *fakeHashira) { f.cacheControl = tc.cacheControl })
			acme := newTenant("tenant_acme", 1, tenantsrest.Active)
			f.put(acme)
			clk := clock.NewFake(epoch)
			r := newTestResolver(t, f, clk, nil)

			mustResolve(t, r, acme.Id)
			clk.Advance(tc.after)
			mustResolve(t, r, acme.Id)
			if calls := f.calls.Load(); calls != tc.wantCalls {
				t.Fatalf("calls = %d, want %d", calls, tc.wantCalls)
			}
		})
	}
}

func TestUnknownTenantIsRefusedAndBrieflyRemembered(t *testing.T) {
	f := newFakeHashira(t)
	clk := clock.NewFake(epoch)
	r := newTestResolver(t, f, clk, nil)
	id := ids.NewV7()

	_, err := r.Resolve(context.Background(), id)
	assertCode(t, err, errs.TenantNotResolved, "unknown tenant")
	_, err = r.Resolve(context.Background(), id)
	assertCode(t, err, errs.TenantNotResolved, "unknown tenant")
	if calls := f.calls.Load(); calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}

	clk.Advance(6 * time.Second)
	_, _ = r.Resolve(context.Background(), id)
	if calls := f.calls.Load(); calls != 2 {
		t.Fatalf("calls = %d, want 2 after the negative ttl", calls)
	}
}

func TestTenantWithoutThisBlockIsUnknown(t *testing.T) {
	f := newFakeHashira(t)
	other := newTenant("tenant_other", 1, tenantsrest.Active)
	other.Placements = tenantsrest.TenantPlacements{"zeni": other.Placements[testBlock]}
	f.put(other)
	r := newTestResolver(t, f, clock.NewFake(epoch), nil)

	_, err := r.Resolve(context.Background(), ids.UUID(other.Id))
	assertCode(t, err, errs.TenantNotResolved, "unknown tenant")
}

func TestSuspendedTenantIsRefused(t *testing.T) {
	f := newFakeHashira(t)
	acme := newTenant("tenant_acme", 3, tenantsrest.Suspended)
	f.put(acme)
	r := newTestResolver(t, f, clock.NewFake(epoch), nil)

	_, err := r.Resolve(context.Background(), ids.UUID(acme.Id))
	assertCode(t, err, errs.TenantNotResolved, "tenant is suspended")
}

func TestBreakerServesCacheAndFailsFastForUnknownTenants(t *testing.T) {
	f := newFakeHashira(t)
	acme := newTenant("tenant_acme", 1, tenantsrest.Active)
	f.put(acme)
	clk := clock.NewFake(epoch)
	r := newTestResolver(t, f, clk, nil)
	mustResolve(t, r, acme.Id)

	f.update(func(f *fakeHashira) { f.failWith = http.StatusServiceUnavailable })
	clk.Advance(2 * time.Minute)
	for range 2 {
		mustResolve(t, r, acme.Id)
	}
	if state := r.breaker.readState(); state != breakerOpen {
		t.Fatalf("breaker = %s, want open", state)
	}
	callsWhenOpened := f.calls.Load()

	mustResolve(t, r, acme.Id)
	_, err := r.Resolve(context.Background(), ids.NewV7())
	assertCode(t, err, errs.Unavailable, "tenant registry unavailable")
	if calls := f.calls.Load(); calls != callsWhenOpened {
		t.Fatalf("calls = %d, want %d: an open breaker must not call Hashira", calls, callsWhenOpened)
	}

	f.update(func(f *fakeHashira) { f.failWith = 0 })
	clk.Advance(11 * time.Second)
	mustResolve(t, r, acme.Id)
	if state := r.breaker.readState(); state != breakerClosed {
		t.Fatalf("breaker = %s, want closed after a good probe", state)
	}
}

func TestUnknownTenantWhileHashiraFailsIsUnavailable(t *testing.T) {
	f := newFakeHashira(t)
	f.update(func(f *fakeHashira) { f.failWith = http.StatusInternalServerError })
	r := newTestResolver(t, f, clock.NewFake(epoch), nil)

	_, err := r.Resolve(context.Background(), ids.NewV7())
	assertCode(t, err, errs.Unavailable, "tenant registry unavailable")
	if !errors.Is(err, errUnexpectedStatus) {
		t.Fatalf("error = %v, want the cause kept", err)
	}
}

func TestUnreachableHashiraIsUnavailable(t *testing.T) {
	f := newFakeHashira(t)
	r := newTestResolver(t, f, clock.NewFake(epoch), nil)
	f.server.Close()

	_, err := r.Resolve(context.Background(), ids.NewV7())
	assertCode(t, err, errs.Unavailable, "")
}

func TestRejectedTokenIsReplacedOnce(t *testing.T) {
	f := newFakeHashira(t)
	acme := newTenant("tenant_acme", 1, tenantsrest.Active)
	f.put(acme)
	f.update(func(f *fakeHashira) { f.rejectToken = "token-1" })
	tokens := &rotatingTokens{}
	r := newTestResolver(t, f, clock.NewFake(epoch), tokens)

	mustResolve(t, r, acme.Id)
	if tokens.invalidated != 1 || f.tokens[1] != "token-2" {
		t.Fatalf("invalidated = %d, tokens = %v", tokens.invalidated, f.tokens)
	}
}

func TestTokenFailureIsUnavailable(t *testing.T) {
	f := newFakeHashira(t)
	r := newTestResolver(t, f, clock.NewFake(epoch), &rotatingTokens{err: errors.New("kagi down")})

	_, err := r.Resolve(context.Background(), ids.NewV7())
	assertCode(t, err, errs.Unavailable, "")
	if f.calls.Load() != 0 {
		t.Fatal("Hashira was called without a token")
	}
}

func TestInvalidAnswersAreInternalErrors(t *testing.T) {
	f := newFakeHashira(t)
	bad := newTenant("tenant_bad", 1, tenantsrest.Active)
	bad.Placements[testBlock] = tenantsrest.BlockPlacement{Schema: "pg_catalog", TopicPrefix: "x."}
	f.put(bad)
	r := newTestResolver(t, f, clock.NewFake(epoch), nil)

	_, err := r.Resolve(context.Background(), ids.UUID(bad.Id))
	assertCode(t, err, errs.Internal, "")
}

func TestAnswerForAnotherTenantIsAnInternalError(t *testing.T) {
	r := newTestResolver(t, newFakeHashira(t), clock.NewFake(epoch), nil)
	other := newTenant("tenant_other", 1, tenantsrest.Active)
	view := tenantsrest.TenantPlacementView{TenantId: other.Id, Block: testBlock, Status: tenantsrest.Active, Placement: other.Placements[testBlock], Version: 1}

	e := r.buildViewEntry(ids.NewV7(), view, http.Header{}, epoch)
	if _, err := e.toResult(); !errs.HasCode(err, errs.Internal) {
		t.Fatalf("error = %v, want internal", err)
	}
}

func TestConcurrentMissesShareOneLookup(t *testing.T) {
	f := newFakeHashira(t)
	acme := newTenant("tenant_acme", 1, tenantsrest.Active)
	f.put(acme)
	f.update(func(f *fakeHashira) { f.delay = 50 * time.Millisecond })
	r := newTestResolver(t, f, clock.NewFake(epoch), nil)

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { mustResolve(t, r, acme.Id) })
	}
	wg.Wait()
	if calls := f.calls.Load(); calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestCanceledCallerDoesNotFailTheLookup(t *testing.T) {
	f := newFakeHashira(t)
	acme := newTenant("tenant_acme", 1, tenantsrest.Active)
	f.put(acme)
	r := newTestResolver(t, f, clock.NewFake(epoch), nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := r.Resolve(ctx, ids.UUID(acme.Id)); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidateForcesRevalidation(t *testing.T) {
	f := newFakeHashira(t)
	acme := newTenant("tenant_acme", 1, tenantsrest.Active)
	globex := newTenant("tenant_globex", 1, tenantsrest.Active)
	f.put(acme)
	f.put(globex)
	r := newTestResolver(t, f, clock.NewFake(epoch), nil)
	mustResolve(t, r, acme.Id)
	mustResolve(t, r, globex.Id)

	r.Invalidate(ids.UUID(acme.Id))
	r.Invalidate(ids.NewV7())
	mustResolve(t, r, acme.Id)
	mustResolve(t, r, globex.Id)
	if calls := f.calls.Load(); calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
	if inm := f.readLastIfNoneMatch(); inm != `"1"` {
		t.Fatalf("If-None-Match = %q", inm)
	}

	r.InvalidateAll()
	mustResolve(t, r, acme.Id)
	mustResolve(t, r, globex.Id)
	if calls := f.calls.Load(); calls != 5 {
		t.Fatalf("calls = %d, want 5", calls)
	}
}

func TestAppliedTenantIsServedWhileHashiraIsDown(t *testing.T) {
	f := newFakeHashira(t)
	acme := newTenant("tenant_acme", 1, tenantsrest.Active)
	f.put(acme)
	clk := clock.NewFake(epoch)
	r := newTestResolver(t, f, clk, nil)
	mustResolve(t, r, acme.Id)
	f.update(func(f *fakeHashira) { f.failWith = http.StatusBadGateway })

	suspended := acme
	suspended.Version = 2
	suspended.Status = tenantsrest.Suspended
	r.ApplyTenant(suspended)
	_, err := r.Resolve(context.Background(), ids.UUID(acme.Id))
	assertCode(t, err, errs.TenantNotResolved, "tenant is suspended")

	r.ApplyTenant(acme)
	_, err = r.Resolve(context.Background(), ids.UUID(acme.Id))
	assertCode(t, err, errs.TenantNotResolved, "tenant is suspended")
}

func TestAppliedTenantReplacesANegativeEntry(t *testing.T) {
	f := newFakeHashira(t)
	created := newTenant("tenant_new", 1, tenantsrest.Active)
	r := newTestResolver(t, f, clock.NewFake(epoch), nil)
	_, err := r.Resolve(context.Background(), ids.UUID(created.Id))
	assertCode(t, err, errs.TenantNotResolved, "unknown tenant")

	f.put(created)
	r.ApplyTenant(created)
	mustResolve(t, r, created.Id)
	if inm := f.readLastIfNoneMatch(); inm != `"1"` {
		t.Fatalf("If-None-Match = %q, want the version from the event", inm)
	}
}

func TestAppliedTenantWithoutThisBlockIsUnknown(t *testing.T) {
	f := newFakeHashira(t)
	f.update(func(f *fakeHashira) { f.failWith = http.StatusServiceUnavailable })
	r := newTestResolver(t, f, clock.NewFake(epoch), nil)
	other := newTenant("tenant_other", 1, tenantsrest.Active)
	other.Placements = tenantsrest.TenantPlacements{}

	r.ApplyTenant(other)
	_, err := r.Resolve(context.Background(), ids.UUID(other.Id))
	assertCode(t, err, errs.TenantNotResolved, "unknown tenant")
}

func TestOlderAnswerDoesNotReplaceANewerEntry(t *testing.T) {
	r := newTestResolver(t, newFakeHashira(t), clock.NewFake(epoch), nil)
	acme := newTenant("tenant_acme", 5, tenantsrest.Active)
	r.ApplyTenant(acme)
	id := ids.UUID(acme.Id)

	older := r.buildEntry(id, tenantsrest.Suspended, 4, `"4"`, epoch.Add(time.Minute))
	if got := r.store(id, fetchResult{entry: older}); got.version != 5 || got.suspended {
		t.Fatalf("entry = %+v, want version 5 kept", got)
	}
	notModified := fetchResult{entry: entry{etag: `"4"`, expiresAt: epoch.Add(time.Minute)}, notModified: true}
	if got := r.store(id, notModified); !got.expiresAt.IsZero() {
		t.Fatalf("a 304 for another etag refreshed the entry: %+v", got)
	}
}

func TestNotModifiedWithoutAnETagIsAFailure(t *testing.T) {
	r := newTestResolver(t, newFakeHashira(t), clock.NewFake(epoch), nil)
	doer := stubDoer{status: http.StatusNotModified}
	r.client, _ = tenantsrest.NewClientWithResponses("http://hashira.test", tenantsrest.WithHTTPClient(doer))

	_, err := r.Resolve(context.Background(), ids.NewV7())
	if !errors.Is(err, errUnexpectedStatus) {
		t.Fatalf("error = %v", err)
	}
}

func TestOKWithoutABodyIsAFailure(t *testing.T) {
	r := newTestResolver(t, newFakeHashira(t), clock.NewFake(epoch), nil)
	r.client, _ = tenantsrest.NewClientWithResponses("http://hashira.test", tenantsrest.WithHTTPClient(stubDoer{status: http.StatusOK}))

	_, err := r.Resolve(context.Background(), ids.NewV7())
	if !errors.Is(err, errUnexpectedStatus) {
		t.Fatalf("error = %v", err)
	}
}

type stubDoer struct{ status int }

func (s stubDoer) Do(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: s.status, Header: http.Header{}, Body: http.NoBody, Request: req}, nil
}

func TestNewResolverValidatesConfig(t *testing.T) {
	cases := []struct {
		name   string
		cfg    Config
		tokens TokenSource
	}{
		{"no url", Config{Block: testBlock}, StaticToken("x")},
		{"no block", Config{URL: "http://hashira"}, StaticToken("x")},
		{"negative ttl", Config{URL: "http://hashira", Block: testBlock, DefaultTTL: -time.Second}, StaticToken("x")},
		{"no tokens", Config{URL: "http://hashira", Block: testBlock}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewResolver(tc.cfg, tc.tokens); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestNewResolverAppliesDefaults(t *testing.T) {
	r, err := NewResolver(Config{URL: "http://hashira", Block: testBlock}, StaticToken("x"), WithHTTPClient(http.DefaultClient))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{URL: "http://hashira", Block: testBlock, Timeout: 2 * time.Second, DefaultTTL: time.Minute, NegativeTTL: 5 * time.Second,
		FailureThreshold: 5, OpenFor: 10 * time.Second, Topic: DefaultTopic}
	if r.cfg != want {
		t.Fatalf("config = %+v, want %+v", r.cfg, want)
	}
}

func TestTenantThatDroppedTheBlockIsNotContracted(t *testing.T) {
	f := newFakeHashira(t)
	acme := newTenant("tenant_acme", 1, tenantsrest.Active)
	acme.Entitlements.Modules = []string{}
	f.put(acme)
	r := newTestResolver(t, f, clock.NewFake(epoch), nil)

	_, err := r.Resolve(context.Background(), ids.UUID(acme.Id))
	assertCode(t, err, errs.ModuleNotContracted, "")

	acme.Version = 2
	acme.Entitlements.Modules = []string{testBlock}
	r.ApplyTenant(acme)
	f.update(func(f *fakeHashira) { f.failWith = http.StatusServiceUnavailable })
	mustResolve(t, r, acme.Id)

	acme.Version = 3
	acme.Entitlements.Modules = []string{"zeni"}
	r.ApplyTenant(acme)
	_, err = r.Resolve(context.Background(), ids.UUID(acme.Id))
	assertCode(t, err, errs.ModuleNotContracted, "")
}

func TestTenantNotReadyIsUnavailable(t *testing.T) {
	f := newFakeHashira(t)
	acme := newTenant("tenant_acme", 1, tenantsrest.Active)
	acme.Provisioning.Status = tenantsrest.TenantProvisioningStatusProvisioning
	f.put(acme)
	r := newTestResolver(t, f, clock.NewFake(epoch), nil)

	_, err := r.Resolve(context.Background(), ids.UUID(acme.Id))
	assertCode(t, err, errs.Unavailable, "tenant is being provisioned")

	acme.Version = 2
	acme.Provisioning.Status = tenantsrest.TenantProvisioningStatusFailed
	r.ApplyTenant(acme)
	f.update(func(f *fakeHashira) { f.failWith = http.StatusServiceUnavailable })
	_, err = r.Resolve(context.Background(), ids.UUID(acme.Id))
	assertCode(t, err, errs.Unavailable, "tenant provisioning failed")

	acme.Version = 3
	acme.Provisioning.Status = tenantsrest.TenantProvisioningStatusReady
	r.ApplyTenant(acme)
	mustResolve(t, r, acme.Id)
}
