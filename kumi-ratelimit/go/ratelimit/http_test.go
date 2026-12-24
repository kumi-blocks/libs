package ratelimit

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

type failingLimiter struct{}

func (failingLimiter) Allow(context.Context, Key, Policy) (Decision, error) {
	return Decision{}, ErrValkeyUnavailable
}

func serve(t *testing.T, handler http.Handler, tenant *tenancy.Tenant) *httptest.ResponseRecorder {
	t.Helper()
	ctx := context.Background()
	if tenant != nil {
		ctx = tenancy.WithTenant(ctx, *tenant)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/kura/v1/transactions", nil))
	return rec
}

func newHandler(limiter IRateLimiter, policies PolicyFunc, logs *bytes.Buffer) http.Handler {
	logger := slog.New(slog.NewTextHandler(logs, nil))
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	return NewMiddleware(limiter, "kura", policies, logger)(ok)
}

func TestMiddlewareAnswers429WithHeadersAfterTheBurst(t *testing.T) {
	limiter := NewMemoryLimiter(10, WithMemoryClock(clock.NewFake(start)))
	handler := newHandler(limiter, NewStaticPolicy(Policy{Plan: "pro", RequestsPerSecond: 2, Burst: 2}), &bytes.Buffer{})
	tenant := tenancy.Tenant{ID: ids.NewV7()}

	first := serve(t, handler, &tenant)
	if first.Code != http.StatusNoContent || first.Header().Get("RateLimit-Policy") != `"pro";q=2;w=1;burst=2` || first.Header().Get("RateLimit") != `"pro";r=1;t=1` {
		t.Fatalf("first: %d %v", first.Code, first.Header())
	}
	serve(t, handler, &tenant)
	denied := serve(t, handler, &tenant)

	if denied.Code != http.StatusTooManyRequests || denied.Header().Get("Retry-After") != "1" {
		t.Fatalf("denied: %d %v", denied.Code, denied.Header())
	}
	if !strings.Contains(denied.Body.String(), `"code":"KUMI-0012"`) || denied.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("body %s", denied.Body)
	}
	if denied.Header().Get("RateLimit") != `"pro";r=0;t=1` {
		t.Fatalf("RateLimit = %q", denied.Header().Get("RateLimit"))
	}
}

func TestMiddlewareKeysTheBucketByTenantAndProduct(t *testing.T) {
	var keys []Key
	recorder := limiterFunc(func(_ context.Context, key Key, _ Policy) (Decision, error) {
		keys = append(keys, key)
		return Decision{Allowed: true}, nil
	})
	tenant := tenancy.Tenant{ID: ids.NewV7()}

	serve(t, newHandler(recorder, NewStaticPolicy(Policy{RequestsPerSecond: 1}), &bytes.Buffer{}), &tenant)

	if len(keys) != 1 || keys[0].String() != tenant.ID.String()+":kura" {
		t.Fatalf("keys = %v", keys)
	}
}

func TestMiddlewareFailsOpenWhenTheLimiterFails(t *testing.T) {
	logs := &bytes.Buffer{}
	tenant := tenancy.Tenant{ID: ids.NewV7()}

	rec := serve(t, newHandler(failingLimiter{}, NewStaticPolicy(Policy{RequestsPerSecond: 1}), logs), &tenant)

	if rec.Code != http.StatusNoContent || !strings.Contains(logs.String(), "rate limiter unavailable") {
		t.Fatalf("status %d, logs %q", rec.Code, logs)
	}
	if rec.Header().Get("RateLimit") != "" {
		t.Fatalf("headers set without a decision: %v", rec.Header())
	}
}

func TestMiddlewareSkipsWithoutPolicyOrTenant(t *testing.T) {
	never := limiterFunc(func(context.Context, Key, Policy) (Decision, error) {
		return Decision{}, errors.New("limiter must not be called")
	})
	tenant := tenancy.Tenant{ID: ids.NewV7()}
	logs := &bytes.Buffer{}

	noPolicy := serve(t, newHandler(never, NewStaticPolicy(Policy{}), logs), &tenant)
	noTenant := serve(t, newHandler(never, NewStaticPolicy(Policy{RequestsPerSecond: 1}), logs), nil)

	if noPolicy.Code != http.StatusNoContent || noTenant.Code != http.StatusNoContent || logs.Len() != 0 {
		t.Fatalf("no policy %d, no tenant %d, logs %q", noPolicy.Code, noTenant.Code, logs)
	}
}

func TestMiddlewareUsesThePolicyOfTheTenant(t *testing.T) {
	limiter := NewMemoryLimiter(10, WithMemoryClock(clock.NewFake(start)))
	gold, free := tenancy.Tenant{ID: ids.NewV7()}, tenancy.Tenant{ID: ids.NewV7()}
	policies := func(_ context.Context, t tenancy.Tenant) (Policy, bool) {
		if t.ID == gold.ID {
			return Policy{Plan: "gold", RequestsPerSecond: 3}, true
		}
		return Policy{Plan: "free", RequestsPerSecond: 1}, true
	}
	handler := newHandler(limiter, policies, &bytes.Buffer{})

	codes := map[string][]int{}
	for range 3 {
		codes["gold"] = append(codes["gold"], serve(t, handler, &gold).Code)
		codes["free"] = append(codes["free"], serve(t, handler, &free).Code)
	}

	if codes["gold"][2] != http.StatusNoContent || codes["free"][1] != http.StatusTooManyRequests {
		t.Fatalf("codes = %v", codes)
	}
}

func TestTheRateOfTheContractIsTheOneThatHolds(t *testing.T) {
	fallback := Policy{Plan: "default", RequestsPerSecond: 7, Burst: 9}
	rate := func(rps float64, burst int) *tenancy.Entitlement {
		return &tenancy.Entitlement{Rate: &tenancy.Rate{RPS: rps, Burst: burst}}
	}
	for name, tc := range map[string]struct {
		entitlement *tenancy.Entitlement
		want        Policy
	}{
		"the contract has a rate": {rate(50, 100), Policy{Plan: "contract", RequestsPerSecond: 50, Burst: 100}},
		"a fraction rounds up":    {rate(0.5, 1), Policy{Plan: "contract", RequestsPerSecond: 1, Burst: 1}},
		"more than can be told":   {rate(1e300, 1<<40), Policy{Plan: "contract", RequestsPerSecond: 1_000_000, Burst: 1_000_000}},
		"no rate in the contract": {&tenancy.Entitlement{}, fallback},
		"a rate of zero":          {rate(0, 1), fallback},
		"no contract":             {nil, fallback},
	} {
		got, limited := NewContractPolicy(fallback)(t.Context(), tenancy.Tenant{ID: ids.NewV7(), Entitlement: tc.entitlement})
		if got != tc.want || !limited {
			t.Errorf("%s: policy = %+v, %v, want %+v", name, got, limited, tc.want)
		}
		if _, err := NewMemoryLimiter(10).Allow(t.Context(), Key{TenantID: ids.NewV7()}, got); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, limited := NewContractPolicy(Policy{})(t.Context(), tenancy.Tenant{ID: ids.NewV7()}); limited {
		t.Error("a tenant without a rate is limited with no default")
	}
}

type limiterFunc func(ctx context.Context, key Key, policy Policy) (Decision, error)

func (f limiterFunc) Allow(ctx context.Context, key Key, policy Policy) (Decision, error) {
	return f(ctx, key, policy)
}

func TestAServiceHasABucketTheAppsOfTheTenantCannotUseUp(t *testing.T) {
	type callerKey struct{}
	readService := func(ctx context.Context) (string, bool) {
		service, ok := ctx.Value(callerKey{}).(string)
		return service, ok
	}
	tenant, other := tenancy.Tenant{ID: ids.NewV7()}, tenancy.Tenant{ID: ids.NewV7()}
	limiter := NewMemoryLimiter(10, WithMemoryClock(clock.NewFake(start)))
	handler := NewMiddleware(limiter, "mamori", NewStaticPolicy(Policy{Plan: "pro", RequestsPerSecond: 1, Burst: 2}), slog.New(slog.DiscardHandler),
		WithServiceBuckets(readService, 3))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	countAllowed := func(tenant tenancy.Tenant, service string) int {
		ctx := tenancy.WithTenant(t.Context(), tenant)
		if service != "" {
			ctx = context.WithValue(ctx, callerKey{}, service)
		}
		allowed := 0
		for range 20 {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/mamori/v1/decisions", nil))
			if rec.Code == http.StatusNoContent {
				allowed++
			}
		}
		return allowed
	}

	if got := countAllowed(tenant, ""); got != 2 {
		t.Fatalf("the apps got %d, want 2", got)
	}
	if got := countAllowed(tenant, "kura"); got != 6 {
		t.Fatalf("the service got %d after the apps used theirs up, want 6", got)
	}
	if got := countAllowed(other, "kura"); got != 6 {
		t.Fatalf("the service got %d in another tenant, want 6", got)
	}
	if got := countAllowed(other, ""); got != 2 {
		t.Fatalf("the apps got %d after the service used its up, want 2", got)
	}
}

func TestAScaledPolicyStaysInWhatCanBeTold(t *testing.T) {
	got := Policy{RequestsPerSecond: 1_000_000, Burst: 1_000_000}.scale(3)
	if got.RequestsPerSecond > 1_000_000 || got.Burst > 1_000_000 || !got.IsLimited() {
		t.Fatalf("policy = %+v", got)
	}
	if (Policy{}).scale(3).IsLimited() {
		t.Fatal("no limit became one")
	}
}
