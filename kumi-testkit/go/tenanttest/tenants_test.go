package tenanttest

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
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

func TestExtensionFixtureTurnsTheExtensionOffAndKeepsTheRest(t *testing.T) {
	fixture := NewExtensionFixture("kiroku", 1)
	tenant := fixture.AddTenantWith(NewTenant(), "kura")
	gate, err := fixture.BuildGate()
	if err != nil {
		t.Fatal(err)
	}
	if _, resolveErr := gate.Resolve(context.Background(), tenant.ID); resolveErr != nil {
		t.Fatal(resolveErr)
	}

	off := time.Now().Add(-time.Minute)
	err = fixture.ChangeRecord(tenant.ID, func(rec *registry.Record) {
		extension := rec.Extensions["kiroku"]
		extension.Windows = []registry.Window{{From: extension.Windows[0].From, To: &off}}
		rec.Extensions["kiroku"] = extension
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := gate.Resolve(context.Background(), tenant.ID); !errs.HasCode(err, errs.ExtensionDisabled) {
		t.Fatalf("gate = %v, want KUMI-0018", err)
	}
	if _, err := gate.Resolve(context.Background(), fixture.Tenants[0].ID); err != nil {
		t.Fatalf("the other tenant: %v", err)
	}
	if !fixture.Registry.Admits(tenant.ID, "kiroku", off.Add(-time.Second)) || fixture.Registry.Admits(tenant.ID, "kiroku", off) {
		t.Fatal("events are not split at the switch")
	}
	if rec, _ := fixture.Registry.Lookup(tenant.ID); rec.Version != 2 || len(rec.Products) != 1 {
		t.Fatalf("record = %+v", rec)
	}
	if err := fixture.ChangeRecord(ids.NewV7(), func(*registry.Record) {}); err == nil {
		t.Fatal("changed a tenant that is not there")
	}
}
