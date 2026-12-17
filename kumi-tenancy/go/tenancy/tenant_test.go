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
	want := Tenant{ID: parseID(t, tenantOne), Resources: Resources{Schema: "acme"}}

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

func TestParseSource(t *testing.T) {
	for _, s := range []string{"static", "hashira"} {
		var src Source
		if err := src.UnmarshalText([]byte(s)); err != nil || string(src) != s {
			t.Fatalf("source %q: %v", s, err)
		}
	}
	var src Source
	if err := src.UnmarshalText([]byte("consul")); err == nil {
		t.Fatal("expected an error")
	}
}

func TestValidateSource(t *testing.T) {
	cases := []struct {
		cfg     Config
		wantErr bool
	}{
		{Config{}, false},
		{Config{Source: SourceHashira, Mode: ModeShared}, false},
		{Config{Source: SourceHashira, Mode: ModeSingle}, true},
		{Config{Source: "consul"}, true},
	}
	for _, tc := range cases {
		if err := tc.cfg.ValidateSource(); (err != nil) != tc.wantErr {
			t.Fatalf("%+v: err = %v", tc.cfg, err)
		}
	}
}
