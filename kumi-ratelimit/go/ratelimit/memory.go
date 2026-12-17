package ratelimit

import (
	"context"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

const DefaultMaxEntries = 100_000

var _ IRateLimiter = (*MemoryLimiter)(nil)

type MemoryLimiter struct {
	clock      clock.Clock
	maxEntries int

	mu      sync.Mutex
	buckets map[Key]gcraState
}

type MemoryOption func(*MemoryLimiter)

func WithMemoryClock(c clock.Clock) MemoryOption {
	return func(l *MemoryLimiter) { l.clock = c }
}

func NewMemoryLimiter(maxEntries int, opts ...MemoryOption) *MemoryLimiter {
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	l := &MemoryLimiter{clock: clock.System(), maxEntries: maxEntries, buckets: make(map[Key]gcraState)}
	for _, opt := range opts {
		opt(l)
	}
	return l
}

func (l *MemoryLimiter) Allow(_ context.Context, key Key, policy Policy) (Decision, error) {
	if !policy.IsLimited() {
		return Decision{Allowed: true}, nil
	}
	now := l.clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	state, decision := applyGCRA(l.buckets[key], now, policy)
	if decision.Allowed {
		l.evictIfFull(key, now)
		l.buckets[key] = state
	}
	return decision, nil
}

func (l *MemoryLimiter) CountBuckets() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

func (l *MemoryLimiter) evictIfFull(key Key, now time.Time) {
	if _, ok := l.buckets[key]; ok || len(l.buckets) < l.maxEntries {
		return
	}
	for k, s := range l.buckets {
		if !s.tat.After(now) {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) >= l.maxEntries {
		l.buckets = make(map[Key]gcraState)
	}
}
