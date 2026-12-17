package tenancy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

type Resolver interface {
	Resolve(ctx context.Context, id ids.UUID) (Tenant, error)
}

var _ Resolver = (*StaticResolver)(nil)

type StaticResolver struct {
	tenants map[ids.UUID]Tenant
}

func NewStaticResolver(cfg Config) (*StaticResolver, error) {
	entries, err := cfg.loadEntries()
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("tenancy: no tenants configured")
	}
	tenants := make(map[ids.UUID]Tenant, len(entries))
	schemas := make(map[string]bool, len(entries))
	for _, e := range entries {
		t, err := buildTenant(e)
		if err != nil {
			return nil, err
		}
		if _, ok := tenants[t.ID]; ok {
			return nil, fmt.Errorf("tenancy: tenant %s configured twice", t.ID)
		}
		if schemas[t.Resources.Schema] {
			return nil, fmt.Errorf("tenancy: schema %q assigned to more than one tenant", t.Resources.Schema)
		}
		tenants[t.ID] = t
		schemas[t.Resources.Schema] = true
	}
	return &StaticResolver{tenants: tenants}, nil
}

func (r *StaticResolver) Resolve(_ context.Context, id ids.UUID) (Tenant, error) {
	t, ok := r.tenants[id]
	if !ok {
		return Tenant{}, errs.New(errs.TenantNotResolved, "unknown tenant")
	}
	return t, nil
}

func (r *StaticResolver) ListTenants() []Tenant {
	return slices.SortedFunc(maps.Values(r.tenants), func(a, b Tenant) int {
		return bytes.Compare(a.ID[:], b.ID[:])
	})
}

func resolveClaim(ctx context.Context, r Resolver, claim string) (Tenant, error) {
	id, err := ids.Parse(claim)
	if err != nil || id.IsNil() {
		return Tenant{}, errs.New(errs.TenantNotResolved, "invalid tenant id")
	}
	return r.Resolve(ctx, id)
}
