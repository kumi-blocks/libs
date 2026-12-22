package tenanttest

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

// extensionOnFor is how long the extension of a fixture is on when the test starts, longer than any event in it is old.
const extensionOnFor = 365 * 24 * time.Hour

// Fixture is a tenant registry with active tenants that have the product, the way the Kanri would publish them. With
// Extension set, the tenants have that extension on instead, in the record shape of ADR 41.
type Fixture struct {
	Product   string
	Extension string
	Registry  *registry.Registry
	Tenants   []tenancy.Tenant
	records   []registry.Record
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

// NewExtensionFixture registers count active tenants with extension on.
func NewExtensionFixture(extension string, count int) *Fixture {
	f := &Fixture{Extension: extension, Registry: registry.New()}
	for range count {
		f.AddTenant(NewTenant())
	}
	return f
}

// AddTenant registers tenant, active and with the product or the extension, and returns it.
func (f *Fixture) AddTenant(tenant tenancy.Tenant) tenancy.Tenant {
	return f.AddTenantWith(tenant)
}

// AddTenantWith registers tenant, active, with the product or the extension and the other products it contracted, and
// returns it.
func (f *Fixture) AddTenantWith(tenant tenancy.Tenant, products ...string) tenancy.Tenant {
	contracted := map[string]tenancy.Entitlement{}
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
	if f.Extension == "" {
		contracted[f.Product] = tenancy.Entitlement{}
	} else {
		rec.Extensions = map[string]registry.Extension{f.Extension: {Windows: []registry.Window{{From: rec.UpdatedAt.Add(-extensionOnFor)}}}}
	}
	f.Registry.Apply(rec)
	f.records = append(f.records, rec)
	f.Tenants = append(f.Tenants, tenancy.Tenant{ID: tenant.ID, Kind: tenancy.KindSaaS, Status: tenancy.StatusActive})
	return f.Tenants[len(f.Tenants)-1]
}

// ChangeRecord applies change to the record of a tenant and publishes it as the next version, the way the Kanri does
// when the tenant is suspended, changes contract or switches an extension.
func (f *Fixture) ChangeRecord(id ids.UUID, change func(*registry.Record)) error {
	i := slices.IndexFunc(f.records, func(rec registry.Record) bool { return rec.TenantID == id })
	if i < 0 {
		return fmt.Errorf("tenanttest: tenant %s is not in the fixture", id)
	}
	rec := f.records[i]
	rec.Products, rec.Extensions = maps.Clone(rec.Products), maps.Clone(rec.Extensions)
	change(&rec)
	rec.Version++
	rec.UpdatedAt = time.Now().UTC()
	if err := rec.Validate(); err != nil {
		return err
	}
	f.records[i] = rec
	f.Registry.Apply(rec)
	return nil
}

// BuildGate is the request resolver of the product or of the extension over the fixture's registry.
func (f *Fixture) BuildGate() (*registry.Gate, error) {
	if f.Extension != "" {
		return registry.NewExtensionGate(f.Registry, f.Extension)
	}
	return registry.NewGate(f.Registry, f.Product)
}

// WriteFile writes the registry in the format the file feed reads (TENANCY_FEED=file), with the bytes a license hashes.
func (f *Fixture) WriteFile(path string) error {
	raw, err := registry.EncodeFile(f.records)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}
