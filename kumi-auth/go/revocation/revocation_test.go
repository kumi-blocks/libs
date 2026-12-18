package revocation

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

var (
	quiet   = slog.New(slog.DiscardHandler)
	testNow = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
)

type recordedRevocations struct{ revocations []Revocation }

func (r *recordedRevocations) Record(rev Revocation) { r.revocations = append(r.revocations, rev) }

func parseRecord(t *testing.T, record *kgo.Record) cloudevent.Event {
	t.Helper()
	event, err := cloudevent.ParseRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func TestIsAccessRevoked(t *testing.T) {
	for eventType, want := range map[string]bool{
		"kagi.access.revoked":     false,
		"kagi.access.revoked.v1":  true,
		"kagi.access.revoked.v2":  true,
		"kagi.access.revoked.v12": true,
		"kagi.access.granted.v1":  false,
		"kagi.access.revokedx":    false,
		"kagi.key.rotated.v1":     false,
		"":                        false,
	} {
		if got := IsAccessRevoked(eventType); got != want {
			t.Errorf("%q = %v", eventType, got)
		}
	}
}

func TestEventTypeIsANameTheKagiRelayPublishes(t *testing.T) {
	if err := cloudevent.ValidateNames(cloudevent.BuildSource("kagi"), EventType); err != nil {
		t.Fatal(err)
	}
}

func TestParseRevocationReadsTheRecordBuiltForKagi(t *testing.T) {
	want := Revocation{TenantID: ids.NewV7(), Subject: "user-1", ClientID: "app-1", NotBefore: testNow}
	got, err := ParseRevocation(parseRecord(t, BuildRecord(DefaultTopic, ids.NewV7(), want, EventType)))
	if err != nil {
		t.Fatal(err)
	}
	if got != want || got.IsTenantWide() {
		t.Fatalf("revocation = %+v", got)
	}
	tenantWide := Revocation{TenantID: want.TenantID, NotBefore: testNow}
	if got, err = ParseRevocation(parseRecord(t, BuildRecord(DefaultTopic, ids.NewV7(), tenantWide, EventType))); err != nil || !got.IsTenantWide() {
		t.Fatalf("revocation = %+v, %v", got, err)
	}
}

func TestParseRevocationRejectsInvalidPayloads(t *testing.T) {
	tenantID := ids.NewV7()
	for name, data := range map[string]string{
		"not json":           `{`,
		"no tenant":          `{"not_before":"2026-12-14T12:00:00Z"}`,
		"tenant not a uuid":  `{"tenant_id":"acme","not_before":"2026-12-14T12:00:00Z"}`,
		"another tenant":     `{"tenant_id":"` + ids.NewV7().String() + `","not_before":"2026-12-14T12:00:00Z"}`,
		"no not_before":      `{"tenant_id":"` + tenantID.String() + `"}`,
		"not_before invalid": `{"tenant_id":"` + tenantID.String() + `","not_before":"yesterday"}`,
	} {
		if _, err := ParseRevocation(cloudevent.Event{TenantID: tenantID, Data: []byte(data)}); !errors.Is(err, ErrInvalidRevocation) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestHandlerRecordsOnlyRevocations(t *testing.T) {
	recorded := &recordedRevocations{}
	handle := NewHandler(recorded, quiet)
	rev := Revocation{TenantID: ids.NewV7(), Subject: "user-1", NotBefore: testNow}
	for _, eventType := range []string{"kagi.access.granted.v1", "kagi.access.revoked", EventType} {
		if err := handle(context.Background(), parseRecord(t, BuildRecord(DefaultTopic, ids.NewV7(), rev, eventType))); err != nil {
			t.Fatal(err)
		}
	}
	if len(recorded.revocations) != 1 || recorded.revocations[0] != rev {
		t.Fatalf("recorded = %+v", recorded.revocations)
	}
	if err := handle(context.Background(), cloudevent.Event{Type: EventType, Data: []byte(`{}`)}); !errors.Is(err, ErrInvalidRevocation) {
		t.Fatalf("err = %v", err)
	}
}

func TestRegistryMatchesTenantSubjectAndClient(t *testing.T) {
	fake := clock.NewFake(testNow)
	registry := NewRegistry(20*time.Minute, WithClock(fake))
	tenantID, otherTenant, revokedTenant := ids.NewV7(), ids.NewV7(), ids.NewV7()
	registry.Record(Revocation{TenantID: tenantID, Subject: "user-revoked", ClientID: "app-revoked", NotBefore: testNow})
	registry.Record(Revocation{TenantID: revokedTenant, NotBefore: testNow})
	before, after := testNow.Add(-time.Second), testNow.Add(time.Second)
	cases := map[string]struct {
		claims auth.Claims
		want   bool
	}{
		"subject before":         {auth.Claims{TenantID: tenantID, Subject: "user-revoked", IssuedAt: before}, true},
		"subject after":          {auth.Claims{TenantID: tenantID, Subject: "user-revoked", IssuedAt: after}, false},
		"subject at not_before":  {auth.Claims{TenantID: tenantID, Subject: "user-revoked", IssuedAt: testNow}, false},
		"client before":          {auth.Claims{TenantID: tenantID, Subject: "svc", ClientID: "app-revoked", IssuedAt: before}, true},
		"other subject":          {auth.Claims{TenantID: tenantID, Subject: "user-1", ClientID: "app-1", IssuedAt: before}, false},
		"same subject elsewhere": {auth.Claims{TenantID: otherTenant, Subject: "user-revoked", IssuedAt: before}, false},
		"tenant before":          {auth.Claims{TenantID: revokedTenant, Subject: "user-1", IssuedAt: before}, true},
		"tenant after":           {auth.Claims{TenantID: revokedTenant, Subject: "user-1", IssuedAt: after}, false},
		"no iat":                 {auth.Claims{TenantID: revokedTenant, Subject: "user-1"}, true},
	}
	for name, tc := range cases {
		if got := registry.IsRevoked(tc.claims); got != tc.want {
			t.Errorf("%s: revoked = %v", name, got)
		}
	}
}

func TestRegistryKeepsTheLatestNotBeforeAndForgetsAfterTheLookback(t *testing.T) {
	fake := clock.NewFake(testNow)
	registry := NewRegistry(20*time.Minute, WithClock(fake))
	tenantID := ids.NewV7()
	claims := auth.Claims{TenantID: tenantID, Subject: "user-1", IssuedAt: testNow.Add(-30 * time.Second)}
	registry.Record(Revocation{TenantID: tenantID, Subject: "user-1", NotBefore: testNow})
	registry.Record(Revocation{TenantID: tenantID, Subject: "user-1", NotBefore: testNow.Add(-time.Minute)})
	if !registry.IsRevoked(claims) {
		t.Fatal("an older revocation must not replace a newer one")
	}
	registry.Record(Revocation{TenantID: tenantID, Subject: "stale", NotBefore: testNow.Add(-21 * time.Minute)})
	if len(registry.entries) != 1 {
		t.Fatalf("entries = %v", registry.entries)
	}
	fake.Advance(20*time.Minute + time.Second)
	if registry.IsRevoked(claims) {
		t.Fatal("revocation must expire after the lookback")
	}
	registry.Record(Revocation{TenantID: ids.NewV7(), NotBefore: fake.Now()})
	if len(registry.entries) != 1 {
		t.Fatalf("expired entries must be dropped, got %v", registry.entries)
	}
}

func TestNewRegistryUsesTheDefaultLookback(t *testing.T) {
	if r := NewRegistry(0); r.lookback != DefaultLookback {
		t.Fatalf("lookback = %s", r.lookback)
	}
}

func TestNewWatcherNeedsBrokersAndRevocations(t *testing.T) {
	if _, err := NewWatcher(WatcherConfig{}, NewRegistry(0)); err == nil {
		t.Fatal("want error without brokers")
	}
	if _, err := NewWatcher(WatcherConfig{Brokers: []string{"localhost:1"}}, nil); err == nil {
		t.Fatal("want error without revocations")
	}
}

func TestWatcherSkipsInvalidRecords(t *testing.T) {
	recorded := &recordedRevocations{}
	w, err := NewWatcher(WatcherConfig{Brokers: []string{"localhost:1"}, Logger: quiet}, recorded)
	if err != nil {
		t.Fatal(err)
	}
	defer w.client.Close()
	if w.Name() != watcherName {
		t.Fatalf("name = %s", w.Name())
	}
	rev := Revocation{TenantID: ids.NewV7(), ClientID: "app-1", NotBefore: testNow}
	invalid := BuildRecord(DefaultTopic, ids.NewV7(), rev, EventType)
	invalid.Value = []byte(`{}`)
	w.handleRecord(context.Background(), &kgo.Record{Topic: DefaultTopic})
	w.handleRecord(context.Background(), invalid)
	w.handleRecord(context.Background(), BuildRecord(DefaultTopic, ids.NewV7(), rev, EventType))
	if len(recorded.revocations) != 1 {
		t.Fatalf("recorded = %+v", recorded.revocations)
	}
}

func TestRunStopsWithTheContext(t *testing.T) {
	w, err := NewWatcher(WatcherConfig{Brokers: []string{"localhost:1"}, Logger: quiet}, NewRegistry(0))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
}
