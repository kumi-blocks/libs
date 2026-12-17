package tenanttest

import (
	"context"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

type Fixture struct {
	Config   tenancy.Config
	Resolver *tenancy.StaticResolver
}

func NewTenant(schema string) tenancy.Tenant {
	return tenancy.Tenant{ID: ids.NewV7(), Resources: tenancy.Resources{Schema: schema}}
}

func NewContext(tenant tenancy.Tenant) context.Context {
	return tenancy.WithTenant(context.Background(), tenant)
}

func NewShared(schemas ...string) (*Fixture, error) {
	entries := make([]string, 0, len(schemas))
	for _, schema := range schemas {
		entries = append(entries, ids.NewV7().String()+"="+schema)
	}
	return newFixture(tenancy.Config{Mode: tenancy.ModeShared, Tenants: strings.Join(entries, ",")})
}

func NewSingle(schema string) (*Fixture, error) {
	return newFixture(tenancy.Config{Mode: tenancy.ModeSingle, TenantID: ids.NewV7().String(), Schema: schema})
}

func newFixture(cfg tenancy.Config) (*Fixture, error) {
	resolver, err := tenancy.NewStaticResolver(cfg)
	if err != nil {
		return nil, err
	}
	return &Fixture{Config: cfg, Resolver: resolver}, nil
}

func (f *Fixture) ListTenants() []tenancy.Tenant {
	return f.Resolver.ListTenants()
}

func (f *Fixture) ListSchemas() []string {
	tenants := f.ListTenants()
	schemas := make([]string, 0, len(tenants))
	for _, tenant := range tenants {
		schemas = append(schemas, tenant.Resources.Schema)
	}
	return schemas
}

func (f *Fixture) FindTenant(t testing.TB, schema string) tenancy.Tenant {
	t.Helper()
	for _, tenant := range f.ListTenants() {
		if tenant.Resources.Schema == schema {
			return tenant
		}
	}
	t.Fatalf("no tenant with schema %s", schema)
	return tenancy.Tenant{}
}
