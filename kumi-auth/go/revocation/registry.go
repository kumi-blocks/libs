package revocation

import (
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

type entryKey struct {
	tenantID ids.UUID
	subject  string
	clientID string
}

// Registry keeps each revocation for the lookback, the longest a token issued before it can still be valid.
type Registry struct {
	clock    clock.Clock
	lookback time.Duration

	mu      sync.RWMutex
	entries map[entryKey]time.Time
}

type RegistryOption func(*Registry)

func WithClock(c clock.Clock) RegistryOption {
	return func(r *Registry) { r.clock = c }
}

func NewRegistry(lookback time.Duration, opts ...RegistryOption) *Registry {
	if lookback <= 0 {
		lookback = DefaultLookback
	}
	r := &Registry{clock: clock.System(), lookback: lookback, entries: map[entryKey]time.Time{}}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

func (r *Registry) Record(rev Revocation) {
	now := r.clock.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dropExpired(now)
	if r.isExpired(rev.NotBefore, now) {
		return
	}
	for _, key := range buildKeys(rev) {
		if current, ok := r.entries[key]; !ok || rev.NotBefore.After(current) {
			r.entries[key] = rev.NotBefore
		}
	}
}

func (r *Registry) IsRevoked(c auth.Claims) bool {
	candidates := []entryKey{{tenantID: c.TenantID}}
	if c.Subject != "" {
		candidates = append(candidates, entryKey{tenantID: c.TenantID, subject: c.Subject})
	}
	if c.ClientID != "" {
		candidates = append(candidates, entryKey{tenantID: c.TenantID, clientID: c.ClientID})
	}
	now := r.clock.Now()
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, key := range candidates {
		if r.matches(key, c.IssuedAt, now) {
			return true
		}
	}
	return false
}

func (r *Registry) matches(key entryKey, issuedAt, now time.Time) bool {
	notBefore, ok := r.entries[key]
	return ok && !r.isExpired(notBefore, now) && issuedAt.Before(notBefore)
}

func (r *Registry) isExpired(notBefore, now time.Time) bool {
	return now.After(notBefore.Add(r.lookback))
}

func (r *Registry) dropExpired(now time.Time) {
	for key, notBefore := range r.entries {
		if r.isExpired(notBefore, now) {
			delete(r.entries, key)
		}
	}
}

func buildKeys(rev Revocation) []entryKey {
	if rev.IsTenantWide() {
		return []entryKey{{tenantID: rev.TenantID}}
	}
	var keys []entryKey
	if rev.Subject != "" {
		keys = append(keys, entryKey{tenantID: rev.TenantID, subject: rev.Subject})
	}
	if rev.ClientID != "" {
		keys = append(keys, entryKey{tenantID: rev.TenantID, clientID: rev.ClientID})
	}
	return keys
}
