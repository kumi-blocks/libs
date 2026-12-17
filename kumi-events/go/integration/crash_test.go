//go:build integration

package integration_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/relay"
)

var errCrashAfterPublish = errors.New("worker crashed after publish")

type crashingSource struct {
	relay.Source
}

func (s crashingSource) ProcessBatch(ctx context.Context, fn func(context.Context, relay.Batch) error) error {
	return s.Source.ProcessBatch(ctx, func(ctx context.Context, batch relay.Batch) error {
		return fn(ctx, crashingBatch{Batch: batch})
	})
}

type crashingBatch struct {
	relay.Batch
}

func (crashingBatch) MarkPublished(context.Context, ...ids.UUID) error {
	return errCrashAfterPublish
}

func TestCrashBetweenPublishAndMarkRepublishesWithTheSameEventIDInOrder(t *testing.T) {
	const topic = "kumi.it.crash"
	createTopic(t, topic, 1)
	two := tenants.FindTenant(t, schemaTwo)
	writeOutbox(context.Background(), t, two, buildMessage(topic, "a", 1), buildMessage(topic, "a", 2), buildMessage(topic, "b", 1))
	producer := newProducer(t)
	crashing, err := relay.New(crashingSource{Source: relay.NewPostgresSource(database, two)}, producer, relay.Config{Source: "kumi/core-kura", Logger: quiet})
	if err != nil {
		t.Fatal(err)
	}

	if err := crashing.RelayPending(context.Background()); !errors.Is(err, errCrashAfterPublish) {
		t.Fatalf("err = %v, want %v", err, errCrashAfterPublish)
	}
	if got := readOutboxState(t, two.Resources.Schema, topic); got != (outboxState{pending: 3}) {
		t.Fatalf("outbox after crash = %+v, want 3 pending", got)
	}
	if err := newRelay(t, two, producer).RelayPending(context.Background()); err != nil {
		t.Fatal(err)
	}

	if got := readOutboxState(t, two.Resources.Schema, topic); got != (outboxState{published: 3}) {
		t.Errorf("outbox after restart = %+v, want 3 published", got)
	}
	deliveries := map[ids.UUID]int{}
	versions := map[string][]int64{}
	for _, record := range broker.ReadRecords(t, topic, 6) {
		event, err := cloudevent.ParseRecord(record)
		if err != nil {
			t.Fatal(err)
		}
		deliveries[event.ID]++
		versions[string(record.Key)] = append(versions[string(record.Key)], event.AggregateVersion)
	}
	if len(deliveries) != 3 {
		t.Errorf("distinct event ids = %d, want 3", len(deliveries))
	}
	for id, n := range deliveries {
		if n != 2 {
			t.Errorf("event %s delivered %d times, want 2", id, n)
		}
	}
	want := map[string][]int64{
		cloudevent.BuildPartitionKey(two.ID, "a"): {1, 2, 1, 2},
		cloudevent.BuildPartitionKey(two.ID, "b"): {1, 1},
	}
	if !maps.EqualFunc(versions, want, slices.Equal) {
		t.Errorf("versions per key = %v, want %v", versions, want)
	}
}
