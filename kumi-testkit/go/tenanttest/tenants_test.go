package tenanttest

import (
	"slices"
	"testing"

	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

func TestSharedGivesEachSchemaItsOwnTenant(t *testing.T) {
	fixture, err := NewShared("t_one", "t_two")
	if err != nil {
		t.Fatal(err)
	}
	if fixture.Config.Mode != tenancy.ModeShared || !slices.Equal(slices.Sorted(slices.Values(fixture.ListSchemas())), []string{"t_one", "t_two"}) {
		t.Fatalf("config = %+v, schemas = %v", fixture.Config, fixture.ListSchemas())
	}
	one, two := fixture.FindTenant(t, "t_one"), fixture.FindTenant(t, "t_two")
	if one.ID == two.ID {
		t.Fatal("tenants share an id")
	}
	if got, ok := tenancy.FromContext(NewContext(one)); !ok || got.ID != one.ID {
		t.Fatalf("tenant in context = %+v", got)
	}
}

func TestSingleHasOneTenant(t *testing.T) {
	fixture, err := NewSingle("kura")
	if err != nil {
		t.Fatal(err)
	}
	if fixture.Config.Mode != tenancy.ModeSingle || len(fixture.ListTenants()) != 1 || fixture.FindTenant(t, "kura").ID.String() != fixture.Config.TenantID {
		t.Fatalf("config = %+v, tenants = %+v", fixture.Config, fixture.ListTenants())
	}
}

func TestNewTenantsAreDistinct(t *testing.T) {
	if first, second := NewTenant("shared"), NewTenant("shared"); first.ID == second.ID {
		t.Fatal("tenants share an id")
	}
}
