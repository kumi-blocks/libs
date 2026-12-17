package tenancy

import (
	"context"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

func TestInjectEventTenantWritesExtensionFromContext(t *testing.T) {
	ctx := WithTenant(context.Background(), Tenant{ID: parseID(t, tenantOne)})
	extensions := map[string]any{EventTenantExtension: tenantTwo, "other": "kept"}

	if err := InjectEventTenant(ctx, extensions); err != nil {
		t.Fatal(err)
	}

	if extensions[EventTenantExtension] != tenantOne || extensions["other"] != "kept" {
		t.Fatalf("extensions = %v", extensions)
	}
}

func TestInjectEventTenantFailsWithoutTenant(t *testing.T) {
	extensions := map[string]any{}

	err := InjectEventTenant(context.Background(), extensions)

	if !errs.HasCode(err, errs.TenantNotResolved) || len(extensions) != 0 {
		t.Fatalf("got %v, extensions %v", err, extensions)
	}
}

func TestInjectEventTenantFailsOnNilExtensions(t *testing.T) {
	ctx := WithTenant(context.Background(), Tenant{ID: parseID(t, tenantOne)})

	if err := InjectEventTenant(ctx, nil); err == nil {
		t.Fatal("expected error")
	}
}
