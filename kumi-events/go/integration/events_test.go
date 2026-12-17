//go:build integration

package integration_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/kafkatest"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
	"github.com/kumi-blocks/libs/kumi-events/go/relay"
)

func buildMessage(topic, aggregateID string, version int64) outbox.Message {
	return outbox.Message{
		AggregateType:    "account",
		AggregateID:      aggregateID,
		AggregateVersion: version,
		EventType:        "kura.account.changed.v1",
		Topic:            topic,
		Payload:          []byte(aggregateID + "@" + strconv.FormatInt(version, 10)),
	}
}

func countPending(t *testing.T, schema string) int {
	t.Helper()
	var pending int
	query := "SELECT count(*) FROM " + schema + ".outbox WHERE topic = 'kumi.it.keys' AND published_at IS NULL"
	if err := admin.QueryRow(context.Background(), query).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	return pending
}

func TestOutboxIsRelayedPerTenantWithPartitionKeyAndOrder(t *testing.T) {
	ctx := context.Background()
	const topic = "kumi.it.keys"
	createTopic(t, topic, 6)
	one, two := tenants.FindTenant(t, schemaOne), tenants.FindTenant(t, schemaTwo)
	for version := range int64(3) {
		for _, aggregate := range []string{"a", "b", "c"} {
			writeOutbox(ctx, t, one, buildMessage(topic, aggregate, version+1))
		}
	}
	writeOutbox(ctx, t, two, buildMessage(topic, "a", 1))
	producer := newProducer(t)

	if err := newRelay(t, one, producer).RelayPending(ctx); err != nil {
		t.Fatal(err)
	}

	if countPending(t, schemaOne) != 0 || countPending(t, schemaTwo) != 1 {
		t.Fatalf("pending = %d/%d", countPending(t, schemaOne), countPending(t, schemaTwo))
	}
	if err := newRelay(t, two, producer).RelayPending(ctx); err != nil {
		t.Fatal(err)
	}

	byKey := map[string][]string{}
	partitions := map[string]map[int32]bool{}
	for _, r := range broker.ReadRecords(t, topic, 10) {
		key := string(r.Key)
		if key == two.ID.String()+":a" {
			kafkatest.AssertCloudEvent(t, r, kafkatest.CloudEvent{Type: "kura.account.changed.v1", TenantID: two.ID.String(), AggregateID: "a"})
		}
		byKey[key] = append(byKey[key], string(r.Value))
		if partitions[key] == nil {
			partitions[key] = map[int32]bool{}
		}
		partitions[key][r.Partition] = true
	}
	for _, aggregate := range []string{"a", "b", "c"} {
		key := one.ID.String() + ":" + aggregate
		want := []string{aggregate + "@1", aggregate + "@2", aggregate + "@3"}
		if !slices.Equal(byKey[key], want) || len(partitions[key]) != 1 {
			t.Errorf("key %s = %v in partitions %v", key, byKey[key], partitions[key])
		}
		t.Logf("key %s -> %v partitions %v", key, byKey[key], partitions[key])
	}
	if !slices.Equal(byKey[two.ID.String()+":a"], []string{"a@1"}) {
		t.Errorf("tenant two = %v", byKey)
	}
}

func TestOnlyOneReplicaRelaysAnOutboxAtATime(t *testing.T) {
	ctx := context.Background()
	const topic = "kumi.it.replicas"
	createTopic(t, topic, 1)
	one := tenants.FindTenant(t, schemaOne)
	writeOutbox(ctx, t, one, buildMessage(topic, "a", 1))
	source := relay.NewPostgresSource(database, one)

	err := source.ProcessBatch(ctx, func(ctx context.Context, _ relay.Batch) error {
		return source.ProcessBatch(ctx, func(context.Context, relay.Batch) error {
			return errors.New("second replica got the outbox")
		})
	})

	if err != nil {
		t.Fatal(err)
	}
	if err := newRelay(t, one, newProducer(t)).RelayPending(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestReprocessedEventDoesNotRepeatTheEffect(t *testing.T) {
	ctx := context.Background()
	const topic, group = "kumi.it.dedup", "it-dedup"
	createTopic(t, topic, 1)
	one := tenants.FindTenant(t, schemaOne)
	writeOutbox(ctx, t, one, buildMessage(topic, "a", 1))
	producer := newProducer(t)
	r := newRelay(t, one, producer)
	if err := r.RelayPending(ctx); err != nil {
		t.Fatal(err)
	}
	effects := &recorder{}
	deduper := consumer.NewMemoryDeduper()
	startConsumer(t, consumer.Config{Name: group, Topics: []string{topic}}, deduper, func(ctx context.Context, e cloudevent.Event) error {
		tenant, err := tenancy.Require(ctx)
		if err != nil {
			return err
		}
		effects.record(tenant.Resources.Schema + " " + e.ID.String() + " " + string(e.Data))
		return nil
	})
	testkit.WaitFor(t, "first effect", func() bool { return len(effects.list()) == 1 })

	err := database.InTx(tenancy.WithTenant(ctx, one), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE outbox SET published_at = NULL WHERE topic = $1", topic)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.RelayPending(ctx); err != nil {
		t.Fatal(err)
	}
	writeOutbox(ctx, t, one, buildMessage(topic, "a", 2))
	if err = r.RelayPending(ctx); err != nil {
		t.Fatal(err)
	}
	testkit.WaitFor(t, "committed offset", func() bool { return readCommittedOffset(t, group, topic) == 3 })

	got := effects.list()
	if len(got) != 2 {
		t.Fatalf("effects = %v", got)
	}
	records := broker.ReadRecords(t, topic, 3)
	first, err := cloudevent.ParseRecord(records[0])
	if err != nil {
		t.Fatal(err)
	}
	second, err := cloudevent.ParseRecord(records[1])
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Fatalf("expected the same ce-id twice, got %s and %s", first.ID, second.ID)
	}
	t.Logf("3 records consumed, ce-id %s delivered twice, effects = %q", first.ID, got)
}

func TestPersistentFailureReachesTheDeadLetterTopicAndCommits(t *testing.T) {
	ctx := context.Background()
	const topic, group = "kumi.it.poison", "it-poison"
	createTopic(t, topic, 1)
	one := tenants.FindTenant(t, schemaOne)
	writeOutbox(ctx, t, one, buildMessage(topic, "a", 1), buildMessage(topic, "a", 2))
	if err := newRelay(t, one, newProducer(t)).RelayPending(ctx); err != nil {
		t.Fatal(err)
	}
	attempts := &recorder{}
	stop := startConsumer(t, consumer.Config{Name: group, Topics: []string{topic}, MaxAttempts: 3, InitialBackoff: 10e6}, consumer.NewMemoryDeduper(),
		func(_ context.Context, e cloudevent.Event) error {
			attempts.record(string(e.Data))
			if e.AggregateVersion == 1 {
				return errors.New("projection rejected")
			}
			return nil
		})
	testkit.WaitFor(t, "committed offset", func() bool { return readCommittedOffset(t, group, topic) == 2 })
	stop()

	if got := attempts.list(); !slices.Equal(got, []string{"a@1", "a@1", "a@1", "a@2"}) {
		t.Errorf("attempts = %v", got)
	}
	dead := broker.ReadRecords(t, consumer.BuildDeadLetterTopic(group), 1)[0]
	headers := kafkatest.ReadHeaders(dead)
	if string(dead.Value) != "a@1" || string(dead.Key) != one.ID.String()+":a" || headers[consumer.HeaderDeadLetterReason] != "projection rejected" || headers[consumer.HeaderDeadLetterAttempts] != "3" {
		t.Errorf("dead record = %s %s %v", dead.Key, dead.Value, headers)
	}
	t.Logf("attempts = %v; %s: key=%s value=%s reason=%q attempts=%s offset=%s", attempts.list(), dead.Topic, dead.Key, dead.Value,
		headers[consumer.HeaderDeadLetterReason], headers[consumer.HeaderDeadLetterAttempts], headers[consumer.HeaderDeadLetterOffset])
}

func TestTraceGoesFromTheCommandThroughTheRelayToTheConsumer(t *testing.T) {
	ctx := context.Background()
	const topic, group = "kumi.it.trace", "it-trace"
	createTopic(t, topic, 1)
	one := tenants.FindTenant(t, schemaOne)
	commandCtx, command := otel.Tracer("it").Start(ctx, "command")
	m := buildMessage(topic, "a", 1)
	m.Headers = cloudevent.BuildTraceHeaders(commandCtx)
	writeOutbox(commandCtx, t, one, m)
	command.End()
	if err := newRelay(t, one, newProducer(t)).RelayPending(ctx); err != nil {
		t.Fatal(err)
	}
	handled := make(chan trace.SpanContext, 1)
	stop := startConsumer(t, consumer.Config{Name: group, Topics: []string{topic}}, consumer.NewMemoryDeduper(),
		func(ctx context.Context, _ cloudevent.Event) error {
			handled <- trace.SpanContextFromContext(ctx)
			return nil
		})
	handlerSpan := <-handled
	stop()

	found := map[string]struct{ span, parent trace.SpanContext }{}
	for _, s := range spans.Ended() {
		if s.SpanContext().TraceID() == command.SpanContext().TraceID() {
			found[s.Name()] = struct{ span, parent trace.SpanContext }{s.SpanContext(), s.Parent()}
		}
	}
	publish, process := found["publish "+topic], found["process "+topic]
	if publish.parent.SpanID() != command.SpanContext().SpanID() || process.parent.SpanID() != publish.span.SpanID() || handlerSpan.SpanID() != process.span.SpanID() {
		t.Fatalf("broken chain: %+v", found)
	}
	t.Logf("trace %s: command %s -> publish %s -> process %s", command.SpanContext().TraceID(), command.SpanContext().SpanID(), publish.span.SpanID(), process.span.SpanID())
}
