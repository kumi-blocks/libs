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
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/ledger/v1/transactions", nil))
	return rec
}

func newHandler(limiter IRateLimiter, policies PolicyFunc, logs *bytes.Buffer) http.Handler {
	logger := slog.New(slog.NewTextHandler(logs, nil))
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	return NewMiddleware(limiter, "ledger", policies, logger)(ok)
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

	if len(keys) != 1 || keys[0].String() != tenant.ID.String()+":ledger" {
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

type limiterFunc func(ctx context.Context, key Key, policy Policy) (Decision, error)

func (f limiterFunc) Allow(ctx context.Context, key Key, policy Policy) (Decision, error) {
	return f(ctx, key, policy)
}
