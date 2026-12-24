package registry

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"go.yaml.in/yaml/v3"
)

type conformanceSuite struct {
	Shares []struct {
		TenantID string `yaml:"tenant_id"`
		Version  int64  `yaml:"version"`
		Share    string `yaml:"share"`
	} `yaml:"shares"`
	Steps []struct {
		Name       string         `yaml:"name"`
		Apply      map[string]any `yaml:"apply"`
		Applied    *bool          `yaml:"applied"`
		Remove     string         `yaml:"remove"`
		Checkpoint *Checkpoint    `yaml:"checkpoint"`
		Matches    *bool          `yaml:"matches"`
		Tenants    int            `yaml:"tenants"`
		Digest     string         `yaml:"digest"`
	} `yaml:"steps"`
	InvalidRecords []struct {
		Name   string         `yaml:"name"`
		Record map[string]any `yaml:"record"`
	} `yaml:"invalid_records"`
	Admission struct {
		Product string          `yaml:"product"`
		Cases   []admissionCase `yaml:"cases"`
	} `yaml:"admission"`
	Extensions []extensionSuite `yaml:"extensions"`
	Erasure    []erasureCase    `yaml:"erasure"`
}

func loadConformance(t *testing.T) conformanceSuite {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "conformance", "registry.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var suite conformanceSuite
	if err := yaml.Unmarshal(raw, &suite); err != nil {
		t.Fatal(err)
	}
	return suite
}

func mustRecord(t *testing.T, fields map[string]any) Record {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := ParseRecord(raw)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestConformanceShares(t *testing.T) {
	for _, s := range loadConformance(t).Shares {
		id, err := ids.Parse(s.TenantID)
		if err != nil {
			t.Fatal(err)
		}
		if got := FormatDigest(HashVersion(id, s.Version)); got != s.Share {
			t.Errorf("share(%s, %d) = %s, want %s", s.TenantID, s.Version, got, s.Share)
		}
	}
}

func TestConformanceSteps(t *testing.T) {
	r := New()
	for _, step := range loadConformance(t).Steps {
		switch {
		case step.Apply != nil:
			if applied := r.Apply(mustRecord(t, step.Apply)); step.Applied != nil && applied != *step.Applied {
				t.Errorf("%s: applied = %v, want %v", step.Name, applied, *step.Applied)
			}
		case step.Remove != "":
			id, err := ids.Parse(step.Remove)
			if err != nil {
				t.Fatal(err)
			}
			r.Remove(id)
		case step.Checkpoint != nil:
			if got := r.Matches(*step.Checkpoint); got != *step.Matches {
				t.Errorf("%s: matches = %v, want %v", step.Name, got, *step.Matches)
			}
		}
		count, digest := r.ReadDigest()
		if count != step.Tenants || FormatDigest(digest) != step.Digest {
			t.Errorf("%s: registry = %d %s, want %d %s", step.Name, count, FormatDigest(digest), step.Tenants, step.Digest)
		}
	}
}

func TestConformanceInvalidRecords(t *testing.T) {
	for _, c := range loadConformance(t).InvalidRecords {
		raw, err := json.Marshal(c.Record)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseRecord(raw); err == nil {
			t.Errorf("%s: record accepted", c.Name)
		}
	}
}

type admissionCase struct {
	Name         string   `yaml:"name"`
	Status       string   `yaml:"status"`
	Products     []string `yaml:"products"`
	UsageBlocked bool     `yaml:"usage_blocked"`
	Code         string   `yaml:"code"`
}

func TestConformanceAdmission(t *testing.T) {
	suite := loadConformance(t).Admission
	for _, c := range suite.Cases {
		t.Run(c.Name, func(t *testing.T) { checkAdmission(t, suite.Product, c) })
	}
}

func checkAdmission(t *testing.T, product string, c admissionCase) {
	t.Helper()
	r := New()
	id := ids.NewV7()
	if c.Status != "" {
		products := map[string]tenancy.Entitlement{}
		for _, p := range c.Products {
			products[p] = tenancy.Entitlement{UsageBlocked: c.UsageBlocked, ResourceLimits: map[string]int64{"ledgers": 5}}
		}
		r.Apply(Record{TenantID: id, Version: 1, Status: tenancy.Status(c.Status), Products: products})
	}
	gate, err := NewGate(r, product)
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := gate.Resolve(context.Background(), id)
	if c.Code == "" {
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if tenant.ID != id || tenant.Status != tenancy.StatusActive || tenant.Entitlement.ResourceLimits["ledgers"] != 5 {
			t.Fatalf("tenant = %+v", tenant)
		}
		return
	}
	def, ok := errs.Lookup(errs.Code(c.Code))
	if !ok || !errs.HasCode(err, def) {
		t.Fatalf("error = %v, want %s", err, c.Code)
	}
}

func TestListTenantsKeepsEveryStatusInIDOrder(t *testing.T) {
	r := New()
	raw := []string{"01900000-0000-7000-8000-000000000003", "01900000-0000-7000-8000-000000000001", "01900000-0000-7000-8000-000000000002"}
	statuses := []tenancy.Status{tenancy.StatusSuspended, tenancy.StatusActive, tenancy.StatusClosed}
	for i, id := range raw {
		r.Apply(Record{TenantID: parseTenantID(t, id), Version: 1, Status: statuses[i]})
	}

	got := r.ListTenants()

	want := []tenancy.Tenant{
		{ID: parseTenantID(t, raw[1]), Kind: tenancy.KindSaaS, Status: tenancy.StatusActive},
		{ID: parseTenantID(t, raw[2]), Kind: tenancy.KindSaaS, Status: tenancy.StatusClosed},
		{ID: parseTenantID(t, raw[0]), Kind: tenancy.KindSaaS, Status: tenancy.StatusSuspended},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func parseTenantID(t *testing.T, s string) ids.UUID {
	t.Helper()
	id, err := ids.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
