package tenancy

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

type Status string

const (
	StatusProvisioning Status = "provisioning"
	StatusActive       Status = "active"
	StatusSuspended    Status = "suspended"
	StatusClosed       Status = "closed"
)

func (s Status) IsKnown() bool {
	switch s {
	case StatusProvisioning, StatusActive, StatusSuspended, StatusClosed:
		return true
	default:
		return false
	}
}

// Kind is what a tenant is to Kumi: a customer of our SaaS, a customer that runs its own installation, or Kumi itself
// (ADR 39, ADR 41).
type Kind string

const (
	KindSaaS     Kind = "saas"
	KindBYOC     Kind = "byoc"
	KindPlatform Kind = "platform"
)

func (k Kind) IsKnown() bool {
	switch k {
	case KindSaaS, KindBYOC, KindPlatform:
		return true
	default:
		return false
	}
}

// Rate is the plan rate limit of a product; nil means the plan sets none.
type Rate struct {
	RPS   float64 `json:"rps"`
	Burst int     `json:"burst"`
}

// Entitlement is what the contract of a tenant allows on one product (ADR 04, ADR 09).
type Entitlement struct {
	Rate           *Rate            `json:"rate"`
	ResourceLimits map[string]int64 `json:"resource_limits"`
	UsageBlocked   bool             `json:"usage_blocked"`
}

// Tenant is the tenant of a request or an event. Kind, Status and Entitlement are set when the tenant registry admitted
// it; an event tenant has only the ID. Where the data lives is the product's, not the tenant's (ADR 21).
type Tenant struct {
	ID          ids.UUID
	Kind        Kind
	Status      Status
	Entitlement *Entitlement
}

type contextKey struct{}

func WithTenant(ctx context.Context, t Tenant) context.Context {
	return context.WithValue(ctx, contextKey{}, t)
}

func FromContext(ctx context.Context) (Tenant, bool) {
	t, ok := ctx.Value(contextKey{}).(Tenant)
	return t, ok && !t.ID.IsNil()
}

func Require(ctx context.Context) (Tenant, error) {
	t, ok := FromContext(ctx)
	if !ok {
		return Tenant{}, errs.New(errs.TenantNotResolved, "no tenant in context")
	}
	return t, nil
}
