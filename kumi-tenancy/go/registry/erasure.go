package registry

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

// Erasure is the order of Kanri to erase the data of a closed tenant (ADR 44).
type Erasure struct {
	ID   ids.UUID            `json:"id"`
	Mode tenancy.ErasureMode `json:"mode"`
}

// ErasureOrder is one erasure under way and the tenant it erases.
type ErasureOrder struct {
	ID     ids.UUID
	Tenant tenancy.Tenant
}

func (r Record) validateErasure() error {
	if r.Erasure == nil {
		return nil
	}
	switch {
	case r.Erasure.ID.IsNil():
		return errors.New("erasure has no id")
	case !r.Erasure.Mode.IsKnown():
		return fmt.Errorf("erasure has unknown mode %q", r.Erasure.Mode)
	case r.Status != tenancy.StatusClosed:
		return fmt.Errorf("erasure of a tenant that is %s, not closed", r.Status)
	case r.readKind() == tenancy.KindPlatform:
		return errors.New("erasure of the platform tenant")
	}
	return nil
}

func (r Record) readErasureMode() tenancy.ErasureMode {
	if r.Erasure == nil {
		return ""
	}
	return r.Erasure.Mode
}

// IsEntryClosed reports whether the tenant is being erased, so every event of it is dropped, whoever it is from. A
// consumer with exceptions to Admits asks this one before them.
func (r *Registry) IsEntryClosed(id ids.UUID) bool {
	rec, _ := r.Lookup(id)
	return rec.readErasureMode().ClosesEntry()
}

// ListErasures is every erasure under way, oldest first.
func (r *Registry) ListErasures() []ErasureOrder {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var orders []ErasureOrder
	for id, rec := range r.records {
		if rec.Erasure != nil {
			orders = append(orders, ErasureOrder{ID: rec.Erasure.ID, Tenant: tenancy.Tenant{ID: id, Kind: rec.Kind, Status: rec.Status, Erasure: rec.Erasure.Mode}})
		}
	}
	slices.SortFunc(orders, func(a, b ErasureOrder) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	return orders
}

// IsStale reports that the feed stopped confirming the registry, as Admits asks. A registry filled by hand is never
// stale.
func (r *Registry) IsStale() bool {
	r.mu.RLock()
	fresh := r.fresh
	r.mu.RUnlock()
	return fresh != nil && fresh.isStale()
}

// FindPlatformTenant is the tenant of Kumi itself, which an installation of a customer does not have.
func (r *Registry) FindPlatformTenant() (tenancy.Tenant, bool) {
	for _, tenant := range r.ListTenants() {
		if tenant.Kind == tenancy.KindPlatform {
			return tenant, true
		}
	}
	return tenancy.Tenant{}, false
}
