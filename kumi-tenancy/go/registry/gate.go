package registry

import (
	"context"
	"errors"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

// Gate is the request resolver: it admits a tenant by the registry (ADR 02 step 3, ADR 21). Use it only on the
// request path: events written before a suspension still have to be consumed.
type Gate struct {
	registry *Registry
	name     string
	clock    clock.Clock
	entitle  func(Record) (tenancy.Entitlement, error)
}

var _ tenancy.Resolver = (*Gate)(nil)

type GateOption func(*Gate)

func WithGateClock(c clock.Clock) GateOption {
	return func(g *Gate) { g.clock = c }
}

// NewGate admits the tenants that contracted product.
func NewGate(registry *Registry, product string, opts ...GateOption) (*Gate, error) {
	g, err := newGate(registry, product, opts)
	if err != nil {
		return nil, err
	}
	g.entitle = g.entitleProduct
	return g, nil
}

// NewExtensionGate admits the tenants that have extension on now (ADR 41).
func NewExtensionGate(registry *Registry, extension string, opts ...GateOption) (*Gate, error) {
	g, err := newGate(registry, extension, opts)
	if err != nil {
		return nil, err
	}
	g.entitle = g.entitleEnabledExtension
	return g, nil
}

// NewExtensionReadGate admits a tenant with extension on or off: what the extension already stored stays readable
// after the customer turns it off (ADR 41 section 4).
func NewExtensionReadGate(registry *Registry, extension string, opts ...GateOption) (*Gate, error) {
	g, err := newGate(registry, extension, opts)
	if err != nil {
		return nil, err
	}
	g.entitle = g.entitleExtension
	return g, nil
}

func newGate(registry *Registry, name string, opts []GateOption) (*Gate, error) {
	if registry == nil || name == "" {
		return nil, errors.New("registry: gate needs a registry and a product or extension")
	}
	g := &Gate{registry: registry, name: name, clock: clock.System()}
	for _, opt := range opts {
		opt(g)
	}
	return g, nil
}

func (g *Gate) Resolve(_ context.Context, id ids.UUID) (tenancy.Tenant, error) {
	rec, ok := g.registry.Lookup(id)
	if !ok {
		return tenancy.Tenant{}, errs.New(errs.TenantNotResolved, "unknown tenant")
	}
	if rec.Status != tenancy.StatusActive {
		return tenancy.Tenant{}, errs.Newf(errs.TenantNotResolved, "tenant is %s", rec.Status)
	}
	entitlement, err := g.entitle(rec)
	if err != nil {
		return tenancy.Tenant{}, err
	}
	return tenancy.Tenant{ID: id, Kind: rec.Kind, Status: rec.Status, Entitlement: &entitlement}, nil
}

func (g *Gate) entitleProduct(rec Record) (tenancy.Entitlement, error) {
	entitlement, ok := rec.Products[g.name]
	if !ok {
		return tenancy.Entitlement{}, errs.Newf(errs.ModuleNotContracted, "product %s is not contracted", g.name)
	}
	if entitlement.UsageBlocked {
		return tenancy.Entitlement{}, errs.Newf(errs.UsageLimitReached, "usage limit reached on %s", g.name)
	}
	return entitlement, nil
}

func (g *Gate) entitleEnabledExtension(rec Record) (tenancy.Entitlement, error) {
	if rec.Extensions != nil && !rec.Extensions[g.name].IsOn(g.clock.Now()) {
		return tenancy.Entitlement{}, errs.Newf(errs.ExtensionDisabled, "extension %s is disabled", g.name)
	}
	return g.entitleExtension(rec)
}

func (g *Gate) entitleExtension(rec Record) (tenancy.Entitlement, error) {
	if rec.Extensions == nil {
		return g.entitleProduct(rec)
	}
	extension := rec.Extensions[g.name]
	return tenancy.Entitlement{Rate: extension.Rate, ResourceLimits: extension.ResourceLimits}, nil
}
