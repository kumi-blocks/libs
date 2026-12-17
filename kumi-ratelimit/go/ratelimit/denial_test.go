package ratelimit

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

type countingLimiter struct {
	next  IRateLimiter
	calls int
	err   error
}

func (c *countingLimiter) Allow(ctx context.Context, key Key, policy Policy) (Decision, error) {
	c.calls++
	if c.err != nil {
		return Decision{}, c.err
	}
	return c.next.Allow(ctx, key, policy)
}

func TestDenialWindowAnswersFromMemoryUntilRetryAfter(t *testing.T) {
	c := clock.NewFake(start)
	backend := &countingLimiter{next: NewMemoryLimiter(10, WithMemoryClock(c))}
	w := NewDenialWindow(backend, 10, c)
	key, policy := newKey(), Policy{RequestsPerSecond: 1, Burst: 1}

	if got := countAllowed(t, w, key, policy, 5); got != 1 {
		t.Fatalf("allowed %d, want 1", got)
	}
	if backend.calls != 2 {
		t.Fatalf("backend calls = %d, want 2 (one allowed, one denied)", backend.calls)
	}
	d, _ := w.Allow(context.Background(), key, policy)
	if d.Allowed || d.RetryAfter != time.Second {
		t.Fatalf("cached denial = %+v", d)
	}

	c.Advance(time.Second)
	if got := countAllowed(t, w, key, policy, 1); got != 1 || backend.calls != 3 {
		t.Fatalf("allowed %d, calls %d after the window", got, backend.calls)
	}
}

func TestDenialWindowSkipsCacheWhenPolicyChanges(t *testing.T) {
	c := clock.NewFake(start)
	backend := &countingLimiter{next: NewMemoryLimiter(10, WithMemoryClock(c))}
	w := NewDenialWindow(backend, 10, c)
	key := newKey()
	countAllowed(t, w, key, Policy{RequestsPerSecond: 1, Burst: 1}, 2)

	countAllowed(t, w, key, Policy{RequestsPerSecond: 10, Burst: 10}, 1)

	if backend.calls != 3 {
		t.Fatalf("backend calls = %d, want the new plan to reach the backend", backend.calls)
	}
}

func TestDenialWindowPassesErrorsThrough(t *testing.T) {
	boom := errors.New("boom")
	w := NewDenialWindow(&countingLimiter{err: boom}, 10, nil)

	if _, err := w.Allow(context.Background(), newKey(), Policy{RequestsPerSecond: 1}); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestDenialWindowDropsExpiredEntriesWhenFull(t *testing.T) {
	c := clock.NewFake(start)
	w := NewDenialWindow(NewMemoryLimiter(10, WithMemoryClock(c)), 1, c)
	policy := Policy{RequestsPerSecond: 1, Burst: 1}
	first := newKey()
	countAllowed(t, w, first, policy, 2)

	c.Advance(2 * time.Second)
	countAllowed(t, w, newKey(), policy, 2)

	w.mu.Lock()
	_, kept := w.denials[first]
	size := len(w.denials)
	w.mu.Unlock()
	if kept || size != 1 {
		t.Fatalf("kept first = %v, size = %d", kept, size)
	}
}
