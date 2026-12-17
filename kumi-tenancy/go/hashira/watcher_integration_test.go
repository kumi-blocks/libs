//go:build integration

package hashira

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/kafkatest"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"
	"github.com/twmb/franz-go/pkg/kgo"
)

func TestEveryReplicaAppliesTenantEvents(t *testing.T) {
	ctx := context.Background()
	broker, err := kafkatest.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(broker.Terminate)
	if err = broker.CreateTopics(ctx, 3, DefaultTopic); err != nil {
		t.Fatal(err)
	}
	f := newFakeHashira(t)
	acme := newTenant("tenant_acme", 1, tenantsrest.Active)
	f.put(acme)
	f.update(func(f *fakeHashira) { f.cacheControl = "max-age=3600" })

	replicas := []*Resolver{newTestResolver(t, f, clock.NewFake(epoch), nil), newTestResolver(t, f, clock.NewFake(epoch), nil)}
	runCtx, cancel := context.WithCancel(ctx)
	stopped := make(chan error, len(replicas))
	for _, r := range replicas {
		mustResolve(t, r, acme.Id)
		w, werr := NewWatcher(WatcherConfig{Brokers: broker.Seeds, Logger: quiet}, r)
		if werr != nil {
			t.Fatal(werr)
		}
		go func() { stopped <- w.Run(runCtx) }()
	}
	t.Cleanup(func() {
		cancel()
		for range replicas {
			if runErr := <-stopped; runErr != nil {
				t.Error(runErr)
			}
		}
	})

	producer, err := kgo.NewClient(kgo.SeedBrokers(broker.Seeds...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(producer.Close)
	suspended := acme
	suspended.Version = 2
	suspended.Status = tenantsrest.Suspended
	f.put(suspended)
	record := buildTenantRecord(t, suspended)
	testkit.WaitFor(t, "both replicas to refuse the suspended tenant", func() bool {
		if err := producer.ProduceSync(ctx, record).FirstErr(); err != nil {
			t.Fatal(err)
		}
		for _, r := range replicas {
			if _, err := r.Resolve(ctx, ids.UUID(acme.Id)); !errs.HasCode(err, errs.TenantNotResolved) {
				return false
			}
		}
		return true
	})
}

func buildTenantRecord(t *testing.T, tenant tenantsrest.Tenant) *kgo.Record {
	t.Helper()
	payload, err := json.Marshal(tenant)
	if err != nil {
		t.Fatal(err)
	}
	record, err := cloudevent.BuildRecord("kumi/platform-hashira", outbox.Message{
		ID: ids.NewV7(), TenantID: ids.NewV7(), AggregateType: "tenant", AggregateID: ids.UUID(tenant.Id).String(),
		AggregateVersion: tenant.Version, EventType: "hashira.tenant.updated.v1", Topic: DefaultTopic, Payload: payload, CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return record
}
