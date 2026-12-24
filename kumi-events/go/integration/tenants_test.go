//go:build integration

package integration_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/libs/kumi-events/go/relay"
)

// stuckProducer never answers until release, like a broker that is slow for one tenant.
type stuckProducer struct {
	started, release chan struct{}
}

func (p stuckProducer) ProduceSync(_ context.Context, records ...*kgo.Record) kgo.ProduceResults {
	close(p.started)
	<-p.release
	results := make(kgo.ProduceResults, 0, len(records))
	for _, r := range records {
		results = append(results, kgo.ProduceResult{Record: r})
	}
	return results
}

func TestATenantThatPublishesSlowlyDoesNotHoldAnother(t *testing.T) {
	const topic = "kumi.it.slow_tenant"
	ctx := context.Background()
	createTopic(t, topic, 1)
	slow, healthy := tenancy.Tenant{ID: ids.NewV7()}, tenancy.Tenant{ID: ids.NewV7()}
	writeOutbox(ctx, t, slow, buildMessage(topic, "a", 1))
	writeOutbox(ctx, t, healthy, buildMessage(topic, "a", 1))
	stuck := stuckProducer{started: make(chan struct{}), release: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- newRelay(t, slow, stuck).RelayPending(ctx) }()
	<-stuck.started

	err := newRelay(t, healthy, newProducer(t)).RelayPending(ctx)
	state := readOutboxState(t, healthy, topic)
	close(stuck.release)

	if err != nil || state != (outboxState{published: 1}) {
		t.Errorf("outbox of the healthy tenant = %+v, err = %v", state, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestTwoReplicasKeepTheOrderOfEveryKeyOfEveryTenant(t *testing.T) {
	const topic, tenantCount, keys, versions = "kumi.it.replica_order", 3, 4, 60
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	createTopic(t, topic, 3)
	writeVersions := func(tenant tenancy.Tenant) {
		for version := range int64(versions) {
			for key := range keys {
				writeOutbox(ctx, t, tenant, buildMessage(topic, fmt.Sprint("key-", key), version+1))
			}
		}
	}
	relayAll := func(tenant tenancy.Tenant, r *relay.Relay) {
		for readOutboxState(t, tenant, topic).published < keys*versions && ctx.Err() == nil {
			if err := r.RelayPending(ctx); err != nil {
				t.Error(err)
				return
			}
		}
	}
	var running sync.WaitGroup
	for range tenantCount {
		tenant := tenancy.Tenant{ID: ids.NewV7()}
		running.Go(func() { writeVersions(tenant) })
		for range 2 {
			r, err := relay.New(relay.NewPostgresSource(database, tenant), newProducer(t), relay.Config{Source: "/kura", BatchSize: 7, Logger: quiet})
			if err != nil {
				t.Fatal(err)
			}
			running.Go(func() { relayAll(tenant, r) })
		}
	}
	running.Wait()

	if got := countKeysInOrder(t, broker.ReadRecords(t, topic, tenantCount*keys*versions)); got != tenantCount*keys {
		t.Fatalf("keys = %d, want %d", got, tenantCount*keys)
	}
}

// countKeysInOrder fails when the versions of a key skip, repeat or go back.
func countKeysInOrder(t *testing.T, records []*kgo.Record) int {
	t.Helper()
	last := map[string]int{}
	for _, record := range records {
		key := string(record.Key)
		last[key]++
		if want := fmt.Sprintf("@%d", last[key]); !strings.HasSuffix(string(record.Value), want) {
			t.Fatalf("key %s: got %s, want version %d", key, record.Value, last[key])
		}
	}
	return len(last)
}
