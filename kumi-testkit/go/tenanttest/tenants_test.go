package tenanttest

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

func TestFixtureAdmitsItsTenantsForTheProduct(t *testing.T) {
	fixture := NewFixture("kura", 2)
	gate, err := fixture.BuildGate()
	if err != nil {
		t.Fatal(err)
	}

	for _, tenant := range fixture.Tenants {
		got, err := gate.Resolve(context.Background(), tenant.ID)
		if err != nil || got.ID != tenant.ID || got.Status != tenancy.StatusActive {
			t.Fatalf("resolve %s = %+v, %v", tenant.ID, got, err)
		}
	}
	if listed := fixture.Registry.ListTenants(); len(listed) != 2 {
		t.Fatalf("registry lists %+v", listed)
	}
}

func TestWriteFileIsWhatTheFileFeedReads(t *testing.T) {
	fixture := NewFixture("nagare", 1)
	path := filepath.Join(t.TempDir(), "tenants.json")

	if err := fixture.WriteFile(path); err != nil {
		t.Fatal(err)
	}
	records, err := registry.ReadFile(path)

	if err != nil || len(records) != 1 || records[0].TenantID != fixture.Tenants[0].ID {
		t.Fatalf("records = %+v, %v", records, err)
	}
}
