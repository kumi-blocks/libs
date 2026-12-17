package tenanttest

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

// Fixture is a tenant registry with active tenants that have the product, the way the Kanri would publish them.
type Fixture struct {
	Product  string
	Registry *registry.Registry
	Tenants  []tenancy.Tenant
	records  []registry.Record
}

func NewTenant() tenancy.Tenant {
	return tenancy.Tenant{ID: ids.NewV7(), Status: tenancy.StatusActive}
}

func NewContext(tenant tenancy.Tenant) context.Context {
	return tenancy.WithTenant(context.Background(), tenant)
}

// NewFixture registers count active tenants with product contracted.
func NewFixture(product string, count int) *Fixture {
	f := &Fixture{Product: product, Registry: registry.New()}
	for range count {
		f.AddTenant(NewTenant())
	}
	return f
}

// AddTenant registers tenant, active and with the product, and returns it.
func (f *Fixture) AddTenant(tenant tenancy.Tenant) tenancy.Tenant {
	return f.AddTenantWith(tenant)
}

// AddTenantWith registers tenant, active, with the product and the other products it contracted, and returns it.
func (f *Fixture) AddTenantWith(tenant tenancy.Tenant, products ...string) tenancy.Tenant {
	contracted := map[string]tenancy.Entitlement{f.Product: {}}
	for _, product := range products {
		contracted[product] = tenancy.Entitlement{}
	}
	rec := registry.Record{
		TenantID:  tenant.ID,
		Version:   1,
		Status:    tenancy.StatusActive,
		Products:  contracted,
		UpdatedAt: time.Now().UTC(),
	}
	f.Registry.Apply(rec)
	f.records = append(f.records, rec)
	f.Tenants = append(f.Tenants, tenancy.Tenant{ID: tenant.ID, Status: tenancy.StatusActive})
	return f.Tenants[len(f.Tenants)-1]
}

// BuildGate is the request resolver of the product over the fixture's registry.
func (f *Fixture) BuildGate() (*registry.Gate, error) {
	return registry.NewGate(f.Registry, f.Product)
}

// WriteFile writes the registry in the format the file feed reads (TENANCY_FEED=file).
func (f *Fixture) WriteFile(path string) error {
	raw, err := json.Marshal(f.records)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}
