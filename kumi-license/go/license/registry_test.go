package license_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/kumi-blocks/libs/kumi-license/go/license"
	"github.com/kumi-blocks/libs/kumi-license/go/license/licensetest"
)

var (
	tenantsOne = []byte("[{\"tenant_id\":\"one\"}]\n")
	tenantsTwo = []byte("[{\"tenant_id\":\"two\"}]\n")
)

func buildLicenseFor(id string, tenants []byte) license.License {
	l := licensetest.BuildLicense([]string{"kura"}, notBefore, expiresAt)
	l.ID = id
	if tenants != nil {
		l.RegistrySHA256 = license.HashRegistry(tenants)
	}
	return l
}

func startWith(t *testing.T, tenants []byte) (*fixture, *license.Checker) {
	t.Helper()
	f := newFixture(t, notBefore.Add(time.Hour))
	f.writeLicense(t, buildLicenseFor("lic-one", tenants))
	return f, f.mustStart(t)
}

func TestVerifyRegistryComparesTheExactBytes(t *testing.T) {
	_, c := startWith(t, tenantsOne)
	if c.ReadStatus().RegistryMatches {
		t.Fatal("matches before any file")
	}
	if err := c.VerifyRegistry(context.Background(), tenantsOne); err != nil || !c.ReadStatus().RegistryMatches {
		t.Fatalf("the file of the license: %v", err)
	}
	for name, raw := range map[string][]byte{
		"another file":   tenantsTwo,
		"one more space": append([]byte(" "), tenantsOne...),
		"no newline":     tenantsOne[:len(tenantsOne)-1],
		"empty":          nil,
	} {
		if err := c.VerifyRegistry(context.Background(), raw); !errors.Is(err, license.ErrRegistryMismatch) || c.ReadStatus().RegistryMatches {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestVerifyRegistryRefusesALicenseWithoutAHash(t *testing.T) {
	_, c := startWith(t, nil)
	if err := c.VerifyRegistry(context.Background(), tenantsOne); !errors.Is(err, license.ErrRegistryMismatch) {
		t.Fatalf("err = %v", err)
	}
}

func TestTheTwoFilesCanBeReplacedInAnyOrder(t *testing.T) {
	t.Run("license first", func(t *testing.T) {
		f, c := startWith(t, tenantsOne)
		if err := c.VerifyRegistry(context.Background(), tenantsOne); err != nil {
			t.Fatal(err)
		}
		f.writeLicense(t, buildLicenseFor("lic-two", tenantsTwo))
		if err := c.VerifyRegistry(context.Background(), tenantsOne); err != nil {
			t.Fatalf("the license is read again only on a mismatch: %v", err)
		}
		if err := c.Check(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := c.VerifyRegistry(context.Background(), tenantsOne); !errors.Is(err, license.ErrRegistryMismatch) {
			t.Fatalf("half of the change: %v", err)
		}
		if err := c.VerifyRegistry(context.Background(), tenantsTwo); err != nil {
			t.Fatalf("the whole change: %v", err)
		}
	})
	t.Run("tenants first", func(t *testing.T) {
		f, c := startWith(t, tenantsOne)
		if err := c.VerifyRegistry(context.Background(), tenantsTwo); !errors.Is(err, license.ErrRegistryMismatch) {
			t.Fatalf("half of the change: %v", err)
		}
		f.writeLicense(t, buildLicenseFor("lic-two", tenantsTwo))
		if err := c.VerifyRegistry(context.Background(), tenantsTwo); err != nil {
			t.Fatalf("the license was not read again: %v", err)
		}
		if got := c.ReadStatus(); got.License.ID != "lic-two" || !got.RegistryMatches {
			t.Fatalf("status = %+v", got)
		}
	})
}

func TestVerifyRegistryReportsAnUnreadableLicenseToo(t *testing.T) {
	f, c := startWith(t, tenantsOne)
	f.write(t, []byte("garbage"))
	err := c.VerifyRegistry(context.Background(), tenantsTwo)
	if !errors.Is(err, license.ErrRegistryMismatch) || !errors.Is(err, license.ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
	if err := c.VerifyRegistry(context.Background(), tenantsOne); err != nil {
		t.Fatalf("the last good license was lost: %v", err)
	}
}

func TestRequireRegistryModeHoldsInBothDirectionsAndOnReload(t *testing.T) {
	for name, tc := range map[string]struct {
		file          bool
		fits, refused []byte
	}{
		"tenants from a file": {file: true, fits: tenantsOne, refused: nil},
		"tenants from kanri":  {file: false, fits: nil, refused: tenantsOne},
	} {
		t.Run(name, func(t *testing.T) {
			_, wrong := startWith(t, tc.refused)
			if err := wrong.RequireRegistryMode(tc.file); !errors.Is(err, license.ErrRegistryMode) {
				t.Fatalf("start = %v", err)
			}

			f, c := startWith(t, tc.fits)
			if err := c.RequireRegistryMode(tc.file); err != nil {
				t.Fatal(err)
			}
			f.writeLicense(t, buildLicenseFor("lic-two", tc.refused))
			if err := c.Check(context.Background()); !errors.Is(err, license.ErrRegistryMode) {
				t.Fatalf("reload = %v", err)
			}
			if got := c.ReadStatus().License.ID; got != "lic-one" {
				t.Fatalf("license = %s, want the previous one", got)
			}
			f.writeLicense(t, buildLicenseFor("lic-three", tc.fits))
			if err := c.Check(context.Background()); err != nil || c.ReadStatus().License.ID != "lic-three" {
				t.Fatalf("a license that fits: %v", err)
			}
		})
	}
}

func TestWithoutAProductAnyLicenseIsAccepted(t *testing.T) {
	f := newFixture(t, notBefore.Add(time.Hour))
	f.cfg.Product = ""
	f.writeLicense(t, buildLicenseFor("lic-one", nil))
	if _, err := f.start(t); err != nil {
		t.Fatal(err)
	}
	f.cfg.Product = "nagare"
	if _, err := f.start(t); err == nil || !strings.Contains(err.Error(), "not licensed") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckerExportsTheRegistryMismatch(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(previous) })
	_, c := startWith(t, tenantsOne)
	registration, err := c.RegisterMetrics()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registration.Unregister() }()
	read := func() []int64 {
		var data metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &data); err != nil {
			t.Fatal(err)
		}
		var values []int64
		for _, m := range data.ScopeMetrics[0].Metrics {
			if m.Name == "kumi.license.registry_mismatch" {
				for _, point := range m.Data.(metricdata.Gauge[int64]).DataPoints {
					values = append(values, point.Value)
				}
			}
		}
		return values
	}

	if got := read(); len(got) != 0 {
		t.Fatalf("mismatch without a file = %v", got)
	}
	_ = c.VerifyRegistry(context.Background(), tenantsTwo)
	if got := read(); len(got) != 1 || got[0] != 1 {
		t.Fatalf("mismatch = %v, want 1", got)
	}
	_ = c.VerifyRegistry(context.Background(), tenantsOne)
	if got := read(); len(got) != 1 || got[0] != 0 {
		t.Fatalf("mismatch = %v, want 0", got)
	}
}
