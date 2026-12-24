package ratelimit

import (
	"context"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

var start = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

func newKey() Key { return Key{TenantID: ids.NewV7(), Product: "ledger"} }

func countAllowed(t *testing.T, l IRateLimiter, key Key, policy Policy, n int) int {
	t.Helper()
	allowed := 0
	for range n {
		d, err := l.Allow(context.Background(), key, policy)
		if err != nil {
			t.Fatal(err)
		}
		if d.Allowed {
			allowed++
		}
	}
	return allowed
}

func TestMemoryLimiterAllowsTheBurstThenRefillsAtTheRate(t *testing.T) {
	c := clock.NewFake(start)
	l := NewMemoryLimiter(10, WithMemoryClock(c))
	key, policy := newKey(), Policy{Plan: "pro", RequestsPerSecond: 10, Burst: 15}

	if got := countAllowed(t, l, key, policy, 20); got != 15 {
		t.Fatalf("allowed %d of 20, want the burst of 15", got)
	}
	d, _ := l.Allow(context.Background(), key, policy)
	if d.Allowed || d.RetryAfter != 100*time.Millisecond || d.Remaining != 0 {
		t.Fatalf("denied decision = %+v", d)
	}

	c.Advance(100 * time.Millisecond)
	if got := countAllowed(t, l, key, policy, 3); got != 1 {
		t.Fatalf("allowed %d after one interval, want 1", got)
	}
}

func TestMemoryLimiterReportsRemainingAndReset(t *testing.T) {
	c := clock.NewFake(start)
	l := NewMemoryLimiter(10, WithMemoryClock(c))
	key, policy := newKey(), Policy{RequestsPerSecond: 2, Burst: 4}

	first, _ := l.Allow(context.Background(), key, policy)
	if !first.Allowed || first.Remaining != 3 || first.ResetAfter != 500*time.Millisecond {
		t.Fatalf("first = %+v", first)
	}
	second, _ := l.Allow(context.Background(), key, policy)
	if second.Remaining != 2 || second.ResetAfter != time.Second {
		t.Fatalf("second = %+v", second)
	}
}

func TestMemoryLimiterKeepsTenantsAndProductsApart(t *testing.T) {
	l := NewMemoryLimiter(10, WithMemoryClock(clock.NewFake(start)))
	policy := Policy{RequestsPerSecond: 1, Burst: 1}
	tenant := ids.NewV7()

	for _, key := range []Key{{TenantID: tenant, Product: "ledger"}, {TenantID: tenant, Product: "nagare"}, {TenantID: ids.NewV7(), Product: "ledger"}} {
		if got := countAllowed(t, l, key, policy, 2); got != 1 {
			t.Fatalf("%s allowed %d, want 1", key, got)
		}
	}
}

func TestMemoryLimiterBurstNeverBelowRate(t *testing.T) {
	l := NewMemoryLimiter(10, WithMemoryClock(clock.NewFake(start)))

	if got := countAllowed(t, l, newKey(), Policy{RequestsPerSecond: 3}, 5); got != 3 {
		t.Fatalf("allowed %d, want 3", got)
	}
}

func TestMemoryLimiterLetsUnlimitedPolicyThrough(t *testing.T) {
	l := NewMemoryLimiter(10)

	if got := countAllowed(t, l, newKey(), Policy{}, 50); got != 50 || l.CountBuckets() != 0 {
		t.Fatalf("allowed %d, buckets %d", got, l.CountBuckets())
	}
}

func TestMemoryLimiterEvictsIdleBucketsWhenFull(t *testing.T) {
	c := clock.NewFake(start)
	l := NewMemoryLimiter(2, WithMemoryClock(c))
	policy := Policy{RequestsPerSecond: 1, Burst: 1}
	countAllowed(t, l, newKey(), policy, 1)
	countAllowed(t, l, newKey(), policy, 1)

	c.Advance(2 * time.Second)
	countAllowed(t, l, newKey(), policy, 1)

	if got := l.CountBuckets(); got != 1 {
		t.Fatalf("buckets = %d, want the idle ones evicted", got)
	}
}

func TestMemoryLimiterResetsWhenFullOfActiveBuckets(t *testing.T) {
	l := NewMemoryLimiter(2, WithMemoryClock(clock.NewFake(start)))
	policy := Policy{RequestsPerSecond: 1, Burst: 1}
	for range 3 {
		countAllowed(t, l, newKey(), policy, 1)
	}

	if got := l.CountBuckets(); got != 1 {
		t.Fatalf("buckets = %d, want 1", got)
	}
}
