package accessaudit_test

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/libs/kumi-auth/go/accessaudit"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

type captureHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *captureHandler) WithGroup(string) slog.Handler { return h }

func readAttrs(r slog.Record) map[string]slog.Value {
	attrs := map[string]slog.Value{}
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value
		return true
	})
	return attrs
}

func newRecorder(t *testing.T, now time.Time) (*accessaudit.Recorder, *captureHandler) {
	t.Helper()
	handler := &captureHandler{}
	r, err := accessaudit.NewRecorder(accessaudit.RecorderConfig{
		Product: "kura", Source: accessaudit.StaticSource{Policy: accessaudit.ReadsSensitive}, Logger: slog.New(handler), Clock: clock.NewFake(now),
	})
	if err != nil {
		t.Fatal(err)
	}
	return r, handler
}

func buildAccess(status int, code string) auth.Access {
	return auth.Access{
		Route:     auth.RouteInfo{Pattern: "GET /v1/balances/{id}", OperationID: "getBalance", Permission: "kura:balances:read", Sensitive: true},
		Method:    "GET",
		Path:      "/v1/balances/1",
		Status:    status,
		ErrorCode: code,
		Claims:    auth.Claims{TenantID: ids.NewV7(), Subject: "user-1", ClientID: "console", TokenID: "jti-1", Name: "Ana"},
		ClientIP:  "203.0.113.7",
	}
}

func TestRecorderWritesOneAccessRecordWithTheAgreedKeys(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	r, handler := newRecorder(t, now)
	a := buildAccess(403, "KUMI-0004")

	r.RecordAccess(context.Background(), a)

	if len(handler.records) != 1 {
		t.Fatalf("records = %d", len(handler.records))
	}
	record := handler.records[0]
	if record.Message != "access" || record.Level != slog.LevelInfo || !record.Time.Equal(now) {
		t.Fatalf("record = %+v", record)
	}
	attrs := readAttrs(record)
	keys := slices.Sorted(func(yield func(string) bool) {
		for k := range attrs {
			if !yield(k) {
				return
			}
		}
	})
	want := []string{"client.ip", "client_id", "error.code", "http.method", "http.route", "http.status", "jti", "kumi.access.id", "kumi.access.sensitive", "kumi.audit", "kumi.product", "route", "sub", "tid", "url.path"}
	if !slices.Equal(keys, want) {
		t.Fatalf("keys = %v", keys)
	}
	checks := map[string]string{
		"kumi.audit": "access", "kumi.product": "kura", "tid": a.Claims.TenantID.String(), "sub": "user-1", "client_id": "console",
		"jti": "jti-1", "route": "getBalance", "http.method": "GET", "http.route": "/v1/balances/{id}", "url.path": "/v1/balances/1", "http.status": "403",
		"error.code": "KUMI-0004", "client.ip": "203.0.113.7", "kumi.access.sensitive": "true",
	}
	for key, value := range checks {
		if got := attrs[key].String(); got != value {
			t.Errorf("%s = %q, want %q", key, got, value)
		}
	}
	id, err := ids.ParseV7(attrs["kumi.access.id"].String())
	if err != nil || !id.Time().Equal(now) {
		t.Fatalf("access id = %v, %v", id, err)
	}
}

func TestRecorderOmitsTheErrorCodeAndSkipsWhatThePolicyDrops(t *testing.T) {
	r, handler := newRecorder(t, time.Now())
	r.RecordAccess(context.Background(), buildAccess(200, ""))
	if len(handler.records) != 1 {
		t.Fatalf("records = %d", len(handler.records))
	}
	if _, ok := readAttrs(handler.records[0])["error.code"]; ok {
		t.Fatal("error.code must be omitted when empty")
	}
	ordinary := buildAccess(200, "")
	ordinary.Route.Sensitive = false
	r.RecordAccess(context.Background(), ordinary)
	write := buildAccess(201, "")
	write.Write = true
	r.RecordAccess(context.Background(), write)
	if len(handler.records) != 1 {
		t.Fatalf("records = %d, want only the sensitive read", len(handler.records))
	}
}

func TestRecorderIsSilentForATenantWithTheTrailOff(t *testing.T) {
	handler := &captureHandler{}
	off := buildAccess(403, "KUMI-0004")
	r, err := accessaudit.NewRecorder(accessaudit.RecorderConfig{
		Product: "kura", Source: accessaudit.StaticSource{Policy: accessaudit.ReadsAll}, Logger: slog.New(handler),
		Enabled: func(tenantID ids.UUID) bool { return tenantID != off.Claims.TenantID },
	})
	if err != nil {
		t.Fatal(err)
	}
	r.RecordAccess(context.Background(), off)
	if len(handler.records) != 0 {
		t.Fatal("a denial of a tenant with the trail off was recorded")
	}
	r.RecordAccess(context.Background(), buildAccess(403, "KUMI-0004"))
	if len(handler.records) != 1 {
		t.Fatalf("records = %d, want the one of the other tenant", len(handler.records))
	}
}

func TestRecorderKeepsWhoCalledWhyItWasRefusedAndTheTenantCited(t *testing.T) {
	r, handler := newRecorder(t, time.Now())
	a := buildAccess(403, "KUMI-0004")
	a.Claims.Caller, a.Denial, a.TargetTenant = auth.CallerOperator, auth.DeniedCaller, "acme\x00"+strings.Repeat("a", 100)
	r.RecordAccess(context.Background(), a)
	attrs := readAttrs(handler.records[0])
	target := attrs["kumi.access.target_tenant"].String()
	if attrs["kumi.caller"].String() != "operator" || attrs["kumi.access.denial"].String() != "caller" {
		t.Fatalf("attrs = %v", attrs)
	}
	if !strings.HasPrefix(target, "acme%00a") || !strings.HasSuffix(target, "…") || len(target) > 64 {
		t.Fatalf("target tenant = %q", target)
	}
}
