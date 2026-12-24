package registry

import (
	"bytes"
	"maps"
	"slices"
	"sync"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

// Registry holds the last state of every tenant and the digest of what it holds.
type Registry struct {
	mu      sync.RWMutex
	records map[ids.UUID]Record
	digest  uint64
	fresh   *freshness
}

func New() *Registry {
	return &Registry{records: map[ids.UUID]Record{}}
}

func (r *Registry) Lookup(id ids.UUID) (Record, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rec, ok := r.records[id]
	return rec, ok
}

// ListTenants is every tenant the registry holds, in any status, sorted by id: the workers that go through every
// tenant still drain a suspended or closed one until its tombstone (ADR 21 section 3).
func (r *Registry) ListTenants() []tenancy.Tenant {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ordered := slices.SortedFunc(maps.Keys(r.records), func(a, b ids.UUID) int { return bytes.Compare(a[:], b[:]) })
	tenants := make([]tenancy.Tenant, 0, len(ordered))
	for _, id := range ordered {
		rec := r.records[id]
		tenants = append(tenants, tenancy.Tenant{ID: id, Kind: rec.Kind, Status: rec.Status, Erasure: rec.readErasureMode()})
	}
	return tenants
}

// Apply keeps rec if it is newer than what the registry has; an older or equal version is a duplicate or a republish.
func (r *Registry) Apply(rec Record) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.applyLocked(rec)
}

func (r *Registry) applyLocked(rec Record) bool {
	rec.Kind = rec.readKind()
	current, ok := r.records[rec.TenantID]
	if ok && current.Version >= rec.Version {
		return false
	}
	if ok {
		r.digest ^= HashVersion(current.TenantID, current.Version)
	}
	r.records[rec.TenantID] = rec
	r.digest ^= HashVersion(rec.TenantID, rec.Version)
	return true
}

func (r *Registry) Remove(id ids.UUID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, ok := r.records[id]
	if !ok {
		return false
	}
	delete(r.records, id)
	r.digest ^= HashVersion(current.TenantID, current.Version)
	return true
}

// Replace swaps the whole content at once, so a request never sees half of a reload.
func (r *Registry) Replace(other *Registry) {
	other.mu.RLock()
	records, digest := other.records, other.digest
	other.mu.RUnlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records, r.digest = records, digest
}

// trackFreshness ties the registry to the feed that fills it. A registry filled by hand is never stale.
func (r *Registry) trackFreshness(f *freshness) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fresh = f
}

// ReadDigest is the tenant count and the digest, comparable with a checkpoint.
func (r *Registry) ReadDigest() (int, uint64) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.records), r.digest
}

func (r *Registry) Matches(c Checkpoint) bool {
	want, err := ParseDigest(c.Digest)
	if err != nil {
		return false
	}
	count, digest := r.ReadDigest()
	return count == c.Tenants && digest == want
}

// BuildFrom loads records into a new registry; two records of the same tenant keep the newer one.
func BuildFrom(records []Record) *Registry {
	r := New()
	for _, rec := range records {
		r.applyLocked(rec)
	}
	return r
}
