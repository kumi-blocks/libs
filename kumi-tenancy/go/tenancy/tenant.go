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

// ErasureMode is the step the erasure of a closed tenant is in (ADR 44). Empty is a tenant with no erasure.
type ErasureMode string

const (
	// ErasureSimulate counts what would go and changes nothing.
	ErasureSimulate ErasureMode = "simulate"
	// ErasureDrain stops the work that makes business data and finishes publishing what exists.
	ErasureDrain ErasureMode = "drain"
	ErasureErase ErasureMode = "erase"
	// ErasurePaused stops an erasure that already began. The entry stays closed: with it open, a late event would write
	// data back in a tenant that is half erased.
	ErasurePaused ErasureMode = "paused"
	// ErasureVerify counts again after the quarantine.
	ErasureVerify ErasureMode = "verify"
)

func (m ErasureMode) IsKnown() bool {
	switch m {
	case ErasureSimulate, ErasureDrain, ErasureErase, ErasurePaused, ErasureVerify:
		return true
	default:
		return false
	}
}

// ClosesEntry is true from the order to erase on: no event of the tenant is accepted and none of its loops makes data.
func (m ErasureMode) ClosesEntry() bool {
	return m == ErasureErase || m == ErasurePaused || m == ErasureVerify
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
// it; an event tenant has only the ID. Erasure is set only in the lists of the registry. Where the data lives is the product's, not the tenant's (ADR 21).
type Tenant struct {
	ID          ids.UUID
	Kind        Kind
	Status      Status
	Entitlement *Entitlement
	Erasure     ErasureMode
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
