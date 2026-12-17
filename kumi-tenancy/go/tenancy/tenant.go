package tenancy

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

type Mode string

const (
	ModeShared Mode = "shared"
	ModeSingle Mode = "single"
)

type Source string

const (
	SourceStatic  Source = "static"
	SourceHashira Source = "hashira"
)

type Resources struct {
	Schema      string
	Database    string
	TopicPrefix string
	Bucket      string
}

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

// Tenant is the tenant of a request. Status and Entitlement are set when the tenant registry admitted it; a resolver
// without registry leaves them empty.
type Tenant struct {
	ID          ids.UUID
	Resources   Resources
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
