package ratelimit

import (
	"context"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

var _ IRateLimiter = (*DenialWindow)(nil)

type denial struct {
	policy  Policy
	retryAt time.Time
	resetAt time.Time
}

type DenialWindow struct {
	next       IRateLimiter
	clock      clock.Clock
	maxEntries int

	mu      sync.Mutex
	denials map[Key]denial
}

func NewDenialWindow(next IRateLimiter, maxEntries int, c clock.Clock) *DenialWindow {
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	if c == nil {
		c = clock.System()
	}
	return &DenialWindow{next: next, clock: c, maxEntries: maxEntries, denials: make(map[Key]denial)}
}

func (w *DenialWindow) Allow(ctx context.Context, key Key, policy Policy) (Decision, error) {
	now := w.clock.Now()
	if decision, ok := w.findDenial(key, policy, now); ok {
		return decision, nil
	}
	decision, err := w.next.Allow(ctx, key, policy)
	if err != nil || decision.Allowed {
		return decision, err
	}
	w.store(key, denial{policy: policy, retryAt: now.Add(decision.RetryAfter), resetAt: now.Add(decision.ResetAfter)}, now)
	return decision, nil
}

func (w *DenialWindow) findDenial(key Key, policy Policy, now time.Time) (Decision, bool) {
	w.mu.Lock()
	d, ok := w.denials[key]
	w.mu.Unlock()
	if !ok || d.policy != policy || !now.Before(d.retryAt) {
		return Decision{}, false
	}
	return Decision{RetryAfter: d.retryAt.Sub(now), ResetAfter: d.resetAt.Sub(now)}, true
}

func (w *DenialWindow) store(key Key, d denial, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.denials) >= w.maxEntries {
		for k, existing := range w.denials {
			if !now.Before(existing.retryAt) {
				delete(w.denials, k)
			}
		}
	}
	if len(w.denials) >= w.maxEntries {
		w.denials = make(map[Key]denial)
	}
	w.denials[key] = d
}
