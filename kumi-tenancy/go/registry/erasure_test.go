package registry

import (
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

type erasureCase struct {
	Name        string `yaml:"name"`
	Mode        string `yaml:"mode"`
	Admits      bool   `yaml:"admits"`
	EntryClosed bool   `yaml:"entry_closed"`
}

func TestConformanceErasure(t *testing.T) {
	cases := loadConformance(t).Erasure
	if len(cases) == 0 {
		t.Fatal("no erasure cases")
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			fields := map[string]any{"tenant_id": ids.NewV7().String(), "version": 1, "status": "closed", "products": map[string]any{},
				"extensions": map[string]any{"kiroku": map[string]any{"always_on": true}}}
			if c.Mode != "" {
				fields["erasure"] = map[string]any{"id": ids.NewV7().String(), "mode": c.Mode}
			}
			rec := mustRecord(t, fields)
			r := New()
			r.Apply(rec)
			if got := r.Admits(rec.TenantID, "kiroku", time.Now()); got != c.Admits {
				t.Errorf("admits = %v, want %v", got, c.Admits)
			}
			if got := r.IsEntryClosed(rec.TenantID); got != c.EntryClosed {
				t.Errorf("entry closed = %v, want %v", got, c.EntryClosed)
			}
			if got := r.ListTenants()[0].Erasure; string(got) != c.Mode {
				t.Errorf("listed mode = %q, want %q", got, c.Mode)
			}
		})
	}
}

// TestAStaleRegistryStillRefusesATenantBeingErased: a stale registry admits what it is not sure of, and the order to
// erase is never taken back.
func TestAStaleRegistryStillRefusesATenantBeingErased(t *testing.T) {
	clk := clock.NewFake(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	r := New()
	erased := buildErased(tenancy.ErasureErase)
	off := Record{TenantID: ids.NewV7(), Version: 1, Status: tenancy.StatusActive, Extensions: map[string]Extension{}}
	r.Apply(erased)
	r.Apply(off)
	r.trackFreshness(newFreshness(clk, time.Minute, slog.New(slog.DiscardHandler)))
	clk.Advance(time.Hour)
	if !r.Admits(off.TenantID, "kiroku", clk.Now()) {
		t.Fatal("the registry is not stale, so the test proves nothing")
	}
	if r.Admits(erased.TenantID, "kiroku", clk.Now()) || r.Admits(erased.TenantID, "kiroku", time.Time{}) {
		t.Error("a tenant being erased was admitted")
	}
}

func TestAnUnknownTenantHasNoClosedEntry(t *testing.T) {
	if New().IsEntryClosed(ids.NewV7()) {
		t.Error("the entry of an unknown tenant is closed")
	}
}

func TestListErasuresIsOldestFirst(t *testing.T) {
	r := New()
	r.Apply(Record{TenantID: ids.NewV7(), Version: 1, Status: tenancy.StatusClosed})
	modes := []tenancy.ErasureMode{tenancy.ErasureSimulate, tenancy.ErasureErase, tenancy.ErasureVerify}
	want, got := make([]ids.UUID, 0, len(modes)), make([]ids.UUID, 0, len(modes))
	for _, mode := range modes {
		rec := buildErased(mode)
		want = append(want, rec.Erasure.ID)
		r.Apply(rec)
	}
	for _, order := range r.ListErasures() {
		got = append(got, order.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("orders = %v, want %v", got, want)
	}
}

func TestFindPlatformTenant(t *testing.T) {
	r := New()
	r.Apply(Record{TenantID: ids.NewV7(), Version: 1, Status: tenancy.StatusActive})
	if _, ok := r.FindPlatformTenant(); ok {
		t.Fatal("found a platform tenant in an installation without one")
	}
	platform := ids.NewV7()
	r.Apply(Record{TenantID: platform, Version: 1, Status: tenancy.StatusActive, Kind: tenancy.KindPlatform})
	if got, ok := r.FindPlatformTenant(); !ok || got.ID != platform {
		t.Fatalf("platform = %+v %v", got, ok)
	}
}

func TestATenantsFileNeverHasAnErasure(t *testing.T) {
	if _, err := EncodeFile([]Record{buildErased(tenancy.ErasureSimulate)}); err == nil {
		t.Error("the file was written with an erasure")
	}
}

func buildErased(mode tenancy.ErasureMode) Record {
	return Record{TenantID: ids.NewV7(), Version: 1, Status: tenancy.StatusClosed, Erasure: &Erasure{ID: ids.NewV7(), Mode: mode}}
}
