package license_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/kumi-blocks/libs/kumi-license/go/license"
	"github.com/kumi-blocks/libs/kumi-license/go/license/licensetest"
)

type fixture struct {
	issuer *licensetest.Issuer
	clock  *clock.Fake
	file   string
	logs   *bytes.Buffer
	cfg    license.Config
}

func newFixture(t *testing.T, now time.Time) *fixture {
	t.Helper()
	f := &fixture{
		issuer: licensetest.NewIssuer(t),
		clock:  clock.NewFake(now),
		file:   filepath.Join(t.TempDir(), "license.jwt"),
		logs:   &bytes.Buffer{},
	}
	f.cfg = license.Config{File: f.file, Product: "ledger", CheckEvery: time.Hour}
	return f
}

func (f *fixture) write(t *testing.T, raw []byte) {
	t.Helper()
	if err := os.WriteFile(f.file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) writeLicense(t *testing.T, l license.License) {
	t.Helper()
	f.write(t, f.issuer.Issue(t, l))
}

func (f *fixture) start(t *testing.T) (*license.Checker, error) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return license.NewChecker(f.cfg, f.issuer.BuildVerifier(t), logger, license.WithClock(f.clock))
}

func (f *fixture) mustStart(t *testing.T) *license.Checker {
	t.Helper()
	c, err := f.start(t)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCheckerRefusesToStart(t *testing.T) {
	now := notBefore.Add(24 * time.Hour)
	other := licensetest.BuildLicense([]string{"nagare"}, notBefore, expiresAt)
	future := licensetest.BuildLicense([]string{"ledger"}, now.Add(time.Hour), expiresAt)
	cases := map[string]func(t *testing.T, f *fixture){
		"missing file":       func(*testing.T, *fixture) {},
		"invalid signature":  func(t *testing.T, f *fixture) { f.write(t, licensetest.NewIssuer(t).Issue(t, other)) },
		"product not listed": func(t *testing.T, f *fixture) { f.writeLicense(t, other) },
		"not valid yet":      func(t *testing.T, f *fixture) { f.writeLicense(t, future) },
		"other deployment": func(t *testing.T, f *fixture) {
			f.cfg.DeploymentID = "globex-prod"
			f.writeLicense(t, licensetest.BuildLicense([]string{"ledger"}, notBefore, expiresAt))
		},
		"bad config": func(t *testing.T, f *fixture) {
			f.cfg.Product = ""
			f.writeLicense(t, licensetest.BuildLicense([]string{"ledger"}, notBefore, expiresAt))
		},
	}
	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, now)
			prepare(t, f)
			if _, err := f.start(t); err == nil {
				t.Fatal("started")
			}
		})
	}
}

func TestCheckerReportsStateOverTime(t *testing.T) {
	f := newFixture(t, expiresAt.Add(-60*24*time.Hour))
	f.writeLicense(t, licensetest.BuildLicense([]string{"ledger"}, notBefore, expiresAt))
	c := f.mustStart(t)

	steps := []struct {
		at    time.Time
		state license.State
		days  int
	}{
		{expiresAt.Add(-60 * 24 * time.Hour), license.StateActive, 60},
		{expiresAt.Add(-30 * 24 * time.Hour), license.StateExpiring, 30},
		{expiresAt.Add(-time.Hour), license.StateExpiring, 0},
		{expiresAt, license.StateExpired, 0},
		{expiresAt.Add(36 * time.Hour), license.StateExpired, -2},
	}
	for _, s := range steps {
		f.clock.Set(s.at)
		got := c.ReadStatus()
		if got.State != s.state || got.DaysRemaining != s.days {
			t.Fatalf("at %s: %s %d, want %s %d", s.at, got.State, got.DaysRemaining, s.state, s.days)
		}
	}
}

func TestExpiredLicenseStillStartsAndBlocksAdminOnly(t *testing.T) {
	f := newFixture(t, expiresAt.Add(time.Hour))
	f.writeLicense(t, licensetest.BuildLicense([]string{"ledger"}, notBefore, expiresAt))

	c := f.mustStart(t)

	err := c.RequireActive(context.Background())
	if !errs.HasCode(err, errs.LicenseExpired) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(f.logs.String(), "license expired") {
		t.Fatalf("logs = %q", f.logs)
	}

	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) })
	rec := httptest.NewRecorder()
	c.NewMiddleware()(ok).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/ledger/v1/ledgers", nil))
	var problem errs.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusForbidden || problem.Code != errs.LicenseExpired.Code {
		t.Fatalf("status %d, problem %+v", rec.Code, problem)
	}
}

func TestActiveLicenseLetsAdminThrough(t *testing.T) {
	f := newFixture(t, notBefore.Add(time.Hour))
	f.writeLicense(t, licensetest.BuildLicense([]string{"ledger"}, notBefore, expiresAt))
	c := f.mustStart(t)

	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) })
	rec := httptest.NewRecorder()
	c.NewMiddleware()(ok).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/ledger/v1/ledgers", nil))

	if rec.Code != http.StatusCreated || c.RequireActive(context.Background()) != nil {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestCheckPicksUpRenewedFileAndKeepsLastGoodOne(t *testing.T) {
	f := newFixture(t, expiresAt.Add(-time.Hour))
	f.writeLicense(t, licensetest.BuildLicense([]string{"ledger"}, notBefore, expiresAt))
	c := f.mustStart(t)
	f.clock.Advance(2 * time.Hour)
	if c.ReadStatus().State != license.StateExpired {
		t.Fatal("not expired")
	}

	f.write(t, []byte("garbage"))
	if err := c.Check(context.Background()); err == nil {
		t.Fatal("garbage accepted")
	}
	if c.ReadStatus().License.ID != "lic-test" || !strings.Contains(f.logs.String(), "keeping the previous license") {
		t.Fatalf("status %+v, logs %q", c.ReadStatus(), f.logs)
	}

	renewed := licensetest.BuildLicense([]string{"ledger"}, notBefore, expiresAt.AddDate(1, 0, 0))
	renewed.ID = "lic-renewed"
	f.writeLicense(t, renewed)
	if err := c.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := c.ReadStatus(); got.License.ID != "lic-renewed" || got.State != license.StateActive {
		t.Fatalf("status = %+v", got)
	}
}

func TestCheckerExportsDaysRemaining(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(provider)
	t.Cleanup(func() { otel.SetMeterProvider(previous) })
	f := newFixture(t, expiresAt.Add(-10*24*time.Hour))
	f.writeLicense(t, licensetest.BuildLicense([]string{"ledger"}, notBefore, expiresAt))
	c := f.mustStart(t)

	registration, err := c.RegisterMetrics()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registration.Unregister() }()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &data); err != nil {
		t.Fatal(err)
	}

	gauge := data.ScopeMetrics[0].Metrics[0]
	points := gauge.Data.(metricdata.Gauge[int64]).DataPoints
	if gauge.Name != "kumi.license.days_remaining" || points[0].Value != 10 {
		t.Fatalf("metric %s = %+v", gauge.Name, points)
	}
}

func TestConfigValidate(t *testing.T) {
	err := license.Config{}.Validate()
	for _, want := range []string{"LICENSE_FILE", "LICENSE_PRODUCT", "LICENSE_CHECK_EVERY"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %s", err, want)
		}
	}
}
