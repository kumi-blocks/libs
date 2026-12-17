package tenancy

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

type Resolver interface {
	Resolve(ctx context.Context, id ids.UUID) (Tenant, error)
}

// IDResolver takes the tenant as given: the tid of an event envelope the platform published (ADR 21 section 3). The
// request path admits tenants by the registry instead.
type IDResolver struct{}

var _ Resolver = IDResolver{}

func (IDResolver) Resolve(_ context.Context, id ids.UUID) (Tenant, error) {
	if id.IsNil() {
		return Tenant{}, errs.New(errs.TenantNotResolved, "nil tenant id")
	}
	return Tenant{ID: id}, nil
}

func resolveClaim(ctx context.Context, r Resolver, claim string) (Tenant, error) {
	id, err := ids.Parse(claim)
	if err != nil || id.IsNil() {
		return Tenant{}, errs.New(errs.TenantNotResolved, "invalid tenant id")
	}
	return r.Resolve(ctx, id)
}
