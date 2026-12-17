package registry

import (
	"context"
	"errors"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

// Gate is the request resolver: it admits a tenant by the registry (ADR 02 step 3, ADR 21). Use it only on the
// request path: events written before a suspension still have to be consumed.
type Gate struct {
	registry *Registry
	product  string
}

var _ tenancy.Resolver = (*Gate)(nil)

func NewGate(registry *Registry, product string) (*Gate, error) {
	if registry == nil || product == "" {
		return nil, errors.New("registry: gate needs a registry and a product")
	}
	return &Gate{registry: registry, product: product}, nil
}

func (g *Gate) Resolve(_ context.Context, id ids.UUID) (tenancy.Tenant, error) {
	rec, err := g.admit(id)
	if err != nil {
		return tenancy.Tenant{}, err
	}
	entitlement := rec.Products[g.product]
	return tenancy.Tenant{ID: id, Status: rec.Status, Entitlement: &entitlement}, nil
}

func (g *Gate) admit(id ids.UUID) (Record, error) {
	rec, ok := g.registry.Lookup(id)
	if !ok {
		return Record{}, errs.New(errs.TenantNotResolved, "unknown tenant")
	}
	if rec.Status != tenancy.StatusActive {
		return Record{}, errs.Newf(errs.TenantNotResolved, "tenant is %s", rec.Status)
	}
	entitlement, ok := rec.Products[g.product]
	if !ok {
		return Record{}, errs.Newf(errs.ModuleNotContracted, "product %s is not contracted", g.product)
	}
	if entitlement.UsageBlocked {
		return Record{}, errs.Newf(errs.UsageLimitReached, "usage limit reached on %s", g.product)
	}
	return rec, nil
}
