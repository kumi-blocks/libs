package tenancy

import (
	"context"
	"errors"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const EventTenantExtension = "tenantid"

func InjectEventTenant(ctx context.Context, extensions map[string]any) error {
	tenant, err := Require(ctx)
	if err != nil {
		return err
	}
	if extensions == nil {
		return errors.New("tenancy: nil event extensions")
	}
	extensions[EventTenantExtension] = tenant.ID.String()
	return nil
}

func ExtractEventTenant(extensions map[string]any) (ids.UUID, error) {
	value, _ := extensions[EventTenantExtension].(string)
	id, err := ids.Parse(value)
	if err != nil || id.IsNil() {
		return ids.Nil, errs.New(errs.TenantNotResolved, "event has no valid tenantid")
	}
	return id, nil
}

func RestoreEventContext(ctx context.Context, resolver Resolver, extensions map[string]any) (context.Context, error) {
	id, err := ExtractEventTenant(extensions)
	if err != nil {
		return ctx, err
	}
	tenant, err := resolver.Resolve(ctx, id)
	if err != nil {
		return ctx, err
	}
	return WithTenant(ctx, tenant), nil
}
