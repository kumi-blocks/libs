package hashira

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"
	"github.com/twmb/franz-go/pkg/kgo"
)

type recordingCache struct {
	applied     []tenantsrest.Tenant
	invalidated []ids.UUID
	all         int
}

func (c *recordingCache) ApplyTenant(t tenantsrest.Tenant) { c.applied = append(c.applied, t) }
func (c *recordingCache) Invalidate(id ids.UUID)           { c.invalidated = append(c.invalidated, id) }
func (c *recordingCache) InvalidateAll()                   { c.all++ }

func TestHandlerAppliesTenantEvents(t *testing.T) {
	acme := newTenant("tenant_acme", 2, tenantsrest.Suspended)
	payload, err := json.Marshal(acme)
	if err != nil {
		t.Fatal(err)
	}
	id := ids.UUID(acme.Id)
	cases := []struct {
		name  string
		event cloudevent.Event
		check func(t *testing.T, c *recordingCache)
	}{
		{"other event types are ignored", cloudevent.Event{Type: "kagi.key.rotated.v1", Subject: id.String(), Data: payload}, func(t *testing.T, c *recordingCache) {
			if len(c.applied)+len(c.invalidated)+c.all != 0 {
				t.Fatalf("cache touched: %+v", c)
			}
		}},
		{"payload is applied", cloudevent.Event{Type: "hashira.tenant.updated.v1", Subject: id.String(), Data: payload}, func(t *testing.T, c *recordingCache) {
			if len(c.applied) != 1 || c.applied[0].Status != tenantsrest.Suspended {
				t.Fatalf("applied = %+v", c.applied)
			}
		}},
		{"unreadable payload invalidates the tenant", cloudevent.Event{Type: "hashira.tenant.provisioned.v1", Subject: id.String(), Data: []byte(`{}`)}, func(t *testing.T, c *recordingCache) {
			if len(c.invalidated) != 1 || c.invalidated[0] != id {
				t.Fatalf("invalidated = %v", c.invalidated)
			}
		}},
		{"no subject drops everything", cloudevent.Event{Type: "hashira.tenant.updated.v1", Data: payload}, func(t *testing.T, c *recordingCache) {
			if c.all != 1 {
				t.Fatalf("all = %d", c.all)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cache := &recordingCache{}
			if err := NewHandler(cache, quiet)(context.Background(), tc.event); err != nil {
				t.Fatal(err)
			}
			tc.check(t, cache)
		})
	}
}

func TestNewWatcherValidates(t *testing.T) {
	if _, err := NewWatcher(WatcherConfig{}, &recordingCache{}); err == nil {
		t.Fatal("expected an error without brokers")
	}
	if _, err := NewWatcher(WatcherConfig{Brokers: []string{"localhost:9092"}}, nil); err == nil {
		t.Fatal("expected an error without a cache")
	}
	w, err := NewWatcher(WatcherConfig{Brokers: []string{"localhost:9092"}}, &recordingCache{})
	if err != nil {
		t.Fatal(err)
	}
	if w.Name() != watcherName {
		t.Fatalf("name = %q", w.Name())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestWatcherSkipsInvalidRecords(t *testing.T) {
	cache := &recordingCache{}
	w, err := NewWatcher(WatcherConfig{Brokers: []string{"localhost:9092"}, Logger: quiet}, cache)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.client.Close)
	w.handleRecord(context.Background(), &kgo.Record{Topic: DefaultTopic})
	if len(cache.applied)+len(cache.invalidated)+cache.all != 0 {
		t.Fatalf("cache touched: %+v", cache)
	}
}
