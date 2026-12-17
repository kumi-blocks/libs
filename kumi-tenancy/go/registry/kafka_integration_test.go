//go:build integration

package registry

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/kafkatest"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

var quiet = slog.New(slog.DiscardHandler)

type topicHarness struct {
	t        *testing.T
	broker   *kafkatest.Broker
	admin    *kadm.Client
	producer *kgo.Client
	topic    string
}

func startBroker(t *testing.T) *kafkatest.Broker {
	t.Helper()
	broker, err := kafkatest.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(broker.Terminate)
	return broker
}

func newHarness(t *testing.T, broker *kafkatest.Broker, topic string) *topicHarness {
	t.Helper()
	producer, err := kgo.NewClient(kgo.SeedBrokers(broker.Seeds...), kgo.DefaultProduceTopic(topic))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(producer.Close)
	return &topicHarness{t: t, broker: broker, admin: kadm.NewClient(producer), producer: producer, topic: topic}
}

func (h *topicHarness) createTopic(partitions int32, policy string) {
	h.t.Helper()
	resp, err := h.admin.CreateTopic(context.Background(), partitions, 1, map[string]*string{"cleanup.policy": &policy}, h.topic)
	if err == nil {
		err = resp.Err
	}
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *topicHarness) deleteTopic() {
	h.t.Helper()
	resp, err := h.admin.DeleteTopic(context.Background(), h.topic)
	if err == nil {
		err = resp.Err
	}
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *topicHarness) produce(key string, value []byte) {
	h.t.Helper()
	if err := h.producer.ProduceSync(context.Background(), &kgo.Record{Key: []byte(key), Value: value}).FirstErr(); err != nil {
		h.t.Fatal(err)
	}
}

func (h *topicHarness) publish(rec Record) {
	h.t.Helper()
	raw, err := json.Marshal(rec)
	if err != nil {
		h.t.Fatal(err)
	}
	h.produce(rec.TenantID.String()+":"+rec.TenantID.String(), raw)
}

func (h *topicHarness) remove(id ids.UUID) {
	h.produce(id.String()+":"+id.String(), nil)
}

func (h *topicHarness) checkpoint(records ...Record) {
	h.t.Helper()
	h.checkpointWith(len(records), BuildFrom(records))
}

func (h *topicHarness) checkpointWith(count int, of *Registry) {
	h.t.Helper()
	_, digest := of.ReadDigest()
	raw, err := json.Marshal(Checkpoint{PublishedAt: time.Now().UTC(), Tenants: count, Digest: FormatDigest(digest)})
	if err != nil {
		h.t.Fatal(err)
	}
	h.produce(CheckpointKey, raw)
}

type replica struct {
	feed     *KafkaFeed
	registry *Registry
	gate     *Gate
	stopped  chan error
}

func startReplica(t *testing.T, h *topicHarness) *replica {
	t.Helper()
	r := New()
	feed, err := NewKafkaFeed(KafkaConfig{Brokers: h.broker.Seeds, Topic: h.topic, Logger: quiet, StaleAfter: time.Hour}, r)
	if err != nil {
		t.Fatal(err)
	}
	gate, err := NewGate(r, "kura", schemaResolver{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	rep := &replica{feed: feed, registry: r, gate: gate, stopped: make(chan error, 1)}
	go func() { rep.stopped <- feed.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-rep.stopped; err != nil {
			t.Error(err)
		}
	})
	return rep
}

func (r *replica) waitReady(t *testing.T) {
	t.Helper()
	waitFor(t, func() bool { return r.feed.Ready(context.Background()) == nil })
}

func (r *replica) admits(id ids.UUID) error {
	_, err := r.gate.Resolve(context.Background(), id)
	return err
}

func record(id ids.UUID, version int64, status tenancy.Status) Record {
	return Record{TenantID: id, Version: version, Status: status, Products: map[string]tenancy.Entitlement{
		"kura": {Rate: &tenancy.Rate{RPS: 50, Burst: 100}, ResourceLimits: map[string]int64{"ledgers": 5}},
	}, UpdatedAt: time.Now().UTC()}
}

func TestReplicasLoadTheTopicBeforeReadyAndFollowTheLifecycle(t *testing.T) {
	broker := startBroker(t)
	h := newHarness(t, broker, DefaultTopic)
	h.createTopic(1, "compact")
	acme, globex := ids.NewV7(), ids.NewV7()
	for v := int64(1); v <= 200; v++ {
		h.publish(record(ids.NewV7(), v, tenancy.StatusActive))
	}
	h.publish(record(acme, 1, tenancy.StatusProvisioning))
	h.publish(record(acme, 2, tenancy.StatusActive))
	h.publish(record(globex, 1, tenancy.StatusActive))

	replicas := []*replica{startReplica(t, h), startReplica(t, h)}
	for _, r := range replicas {
		r.waitReady(t)
		if count, _ := r.registry.ReadDigest(); count != 202 {
			t.Fatalf("ready with %d tenants, want 202", count)
		}
		if err := r.admits(acme); err != nil {
			t.Fatalf("active tenant refused: %v", err)
		}
	}

	h.publish(record(acme, 3, tenancy.StatusSuspended))
	assertAdmission(t, replicas, acme, 3, &errs.TenantNotResolved)
	h.publish(record(acme, 4, tenancy.StatusActive))
	assertAdmission(t, replicas, acme, 4, nil)
	h.publish(record(acme, 5, tenancy.StatusClosed))
	assertAdmission(t, replicas, acme, 5, &errs.TenantNotResolved)

	h.remove(acme)
	for _, r := range replicas {
		waitFor(t, func() bool { _, ok := r.registry.Lookup(acme); return !ok })
		if err := r.admits(acme); !errs.HasCode(err, errs.TenantNotResolved) {
			t.Fatalf("removed tenant: %v", err)
		}
		if err := r.admits(globex); err != nil {
			t.Fatalf("other tenant refused after a tombstone: %v", err)
		}
	}

	late := startReplica(t, h)
	late.waitReady(t)
	if _, ok := late.registry.Lookup(acme); ok {
		t.Fatal("a replica started after the tombstone still knows the removed tenant")
	}
}

func assertAdmission(t *testing.T, replicas []*replica, id ids.UUID, version int64, reject *errs.Definition) {
	t.Helper()
	for _, r := range replicas {
		waitFor(t, func() bool { rec, _ := r.registry.Lookup(id); return rec.Version == version })
		err := r.admits(id)
		if reject == nil && err != nil {
			t.Fatalf("version %d refused: %v", version, err)
		}
		if reject != nil && !errs.HasCode(err, *reject) {
			t.Fatalf("version %d: error = %v, want %s", version, err, reject.Code)
		}
	}
}

func TestEmptyTopicIsReadyAtOnce(t *testing.T) {
	broker := startBroker(t)
	h := newHarness(t, broker, DefaultTopic)
	h.createTopic(1, "compact")
	startReplica(t, h).waitReady(t)
}

func TestReplicaIsNotReadyUntilTheTopicExists(t *testing.T) {
	broker := startBroker(t)
	h := newHarness(t, broker, DefaultTopic)
	r := startReplica(t, h)
	time.Sleep(3 * time.Second)
	if err := r.feed.Ready(context.Background()); !errors.Is(err, ErrNotLoaded) {
		t.Fatalf("ready without a topic: %v", err)
	}
	h.createTopic(1, "compact")
	r.waitReady(t)
}

func TestMisconfiguredTopicStopsTheProduct(t *testing.T) {
	broker := startBroker(t)
	for name, tc := range map[string]struct {
		partitions int32
		policy     string
	}{
		"time retention":        {1, "delete"},
		"compact and delete":    {1, "compact,delete"},
		"more than 1 partition": {3, "compact"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, broker, "kanri.tenant.v1."+ids.NewV7().String())
			h.createTopic(tc.partitions, tc.policy)
			feed, err := NewKafkaFeed(KafkaConfig{Brokers: broker.Seeds, Topic: h.topic, Logger: quiet}, New())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := feed.Run(ctx); !errors.Is(err, ErrTopicMisconfigured) {
				t.Fatalf("run = %v, want ErrTopicMisconfigured", err)
			}
		})
	}
}

func TestCheckpointMismatchReloadsTheTopic(t *testing.T) {
	broker := startBroker(t)
	h := newHarness(t, broker, DefaultTopic)
	h.createTopic(1, "compact")
	acme, ghost := record(ids.NewV7(), 1, tenancy.StatusActive), record(ids.NewV7(), 1, tenancy.StatusActive)
	h.publish(acme)
	h.checkpoint(acme)

	r := startReplica(t, h)
	r.waitReady(t)
	if r.feed.fresh.readAge() > time.Minute {
		t.Fatal("matching checkpoint did not refresh the feed")
	}
	r.registry.Apply(ghost)

	h.checkpoint(acme)
	waitFor(t, func() bool { _, ok := r.registry.Lookup(ghost.TenantID); return !ok })
	if !r.registry.Matches(Checkpoint{Tenants: 1, Digest: FormatDigest(HashVersion(acme.TenantID, 1))}) {
		t.Fatal("registry does not match the topic after the reload")
	}
	if got := r.feed.fresh.mismatches.Load(); got != 0 {
		t.Fatalf("mismatches = %d after a reload that fixed the registry", got)
	}

	h.checkpointWith(2, BuildFrom([]Record{acme, ghost}))
	waitFor(t, func() bool { return r.feed.fresh.mismatches.Load() == 1 })
	if err := r.admits(acme.TenantID); err != nil {
		t.Fatalf("tenant refused while the topic is short: %v", err)
	}
}

func TestTopicLossKeepsTheLastStateUntilKanriRepublishes(t *testing.T) {
	broker := startBroker(t)
	h := newHarness(t, broker, DefaultTopic)
	h.createTopic(1, "compact")
	acme, globex := record(ids.NewV7(), 4, tenancy.StatusActive), record(ids.NewV7(), 2, tenancy.StatusSuspended)
	h.publish(acme)
	h.publish(globex)

	r := startReplica(t, h)
	r.waitReady(t)

	h.deleteTopic()
	h.createTopic(1, "compact")
	time.Sleep(2 * time.Second)
	if err := r.feed.Ready(context.Background()); err != nil {
		t.Fatalf("replica not ready after the topic loss: %v", err)
	}
	if err := r.admits(acme.TenantID); err != nil {
		t.Fatalf("active tenant refused after the topic loss: %v", err)
	}
	if err := r.admits(globex.TenantID); !errs.HasCode(err, errs.TenantNotResolved) {
		t.Fatalf("suspended tenant admitted after the topic loss: %v", err)
	}

	h.publish(acme)
	h.publish(globex)
	h.checkpoint(acme, globex)
	waitFor(t, func() bool {
		return r.feed.fresh.readAge() < time.Minute && r.registry.Matches(Checkpoint{Tenants: 2, Digest: FormatDigest(HashVersion(acme.TenantID, 4) ^ HashVersion(globex.TenantID, 2))})
	})
	if got := r.feed.fresh.mismatches.Load(); got != 0 {
		t.Fatalf("mismatches = %d after the republish", got)
	}

	late := startReplica(t, h)
	late.waitReady(t)
	if count, _ := late.registry.ReadDigest(); count != 2 {
		t.Fatalf("new replica loaded %d tenants from the republished topic, want 2", count)
	}
}
