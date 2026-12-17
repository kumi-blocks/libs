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

type Tenant struct {
	ID        ids.UUID
	Resources Resources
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
