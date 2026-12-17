package tenancy

import (
	"context"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const (
	tenantOne = "01900000-0000-7000-8000-000000000001"
	tenantTwo = "01900000-0000-7000-8000-000000000002"
)

func parseID(t *testing.T, s string) ids.UUID {
	t.Helper()
	id, err := ids.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestRequireReturnsTenantFromContext(t *testing.T) {
	want := Tenant{ID: parseID(t, tenantOne), Status: StatusActive}

	got, err := Require(WithTenant(context.Background(), want))

	if err != nil || got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestRequireFailsWithoutTenant(t *testing.T) {
	for name, ctx := range map[string]context.Context{
		"empty context": context.Background(),
		"nil tenant id": WithTenant(context.Background(), Tenant{}),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Require(ctx); !errs.HasCode(err, errs.TenantNotResolved) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestIDResolverTakesTheTenantAsGiven(t *testing.T) {
	got, err := IDResolver{}.Resolve(context.Background(), parseID(t, tenantTwo))

	if err != nil || got != (Tenant{ID: parseID(t, tenantTwo)}) {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestIDResolverRefusesNilTenant(t *testing.T) {
	if _, err := (IDResolver{}).Resolve(context.Background(), ids.Nil); !errs.HasCode(err, errs.TenantNotResolved) {
		t.Fatalf("got %v", err)
	}
}
