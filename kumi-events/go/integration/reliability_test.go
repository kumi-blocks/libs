//go:build integration

package integration_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/kafkatest"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
	"github.com/kumi-blocks/libs/kumi-events/go/dlq"
	"github.com/kumi-blocks/libs/kumi-events/go/inbox"
	"github.com/kumi-blocks/libs/kumi-events/go/relay"
)

func applyEffect(ctx context.Context, group string, e cloudevent.Event) error {
	tx, ok := inbox.TxFromContext(ctx)
	if !ok {
		return errors.New("effect ran outside the inbox transaction")
	}
	_, err := tx.Exec(ctx, "INSERT INTO effects (consumer, event_id, value) VALUES ($1, $2, $3)", group, e.ID, string(e.Data))
	return err
}

func countRows(t *testing.T, tenant tenancy.Tenant, query string, args ...any) int {
	t.Helper()
	var n int
	err := database.InTx(tenancy.WithTenant(context.Background(), tenant), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, query, args...).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func countEffects(t *testing.T, tenant tenancy.Tenant, group string) int {
	t.Helper()
	return countRows(t, tenant, "SELECT count(*) FROM effects WHERE consumer = $1", group)
}

func newDeadLetterTool(t *testing.T) *dlq.Tool {
	t.Helper()
	tool, err := dlq.New(brokers)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tool.Close)
	return tool
}

func listDeadLetters(t *testing.T, tool *dlq.Tool, group string) []dlq.Entry {
	t.Helper()
	entries, err := tool.List(context.Background(), group, 0)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestInboxAppliesADuplicatedEventOnce(t *testing.T) {
	ctx := context.Background()
	const topic, group = "kura.it_inbox.v1", "it-inbox"
	createTopic(t, topic, 1)
	one := tenants.FindTenant(t, schemaOne)
	writeOutbox(ctx, t, one, buildMessage(topic, "a", 1))
	r := newRelay(t, one, newProducer(t))
	if err := r.RelayPending(ctx); err != nil {
		t.Fatal(err)
	}
	err := database.InTx(tenancy.WithTenant(ctx, one), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE outbox SET published_at = NULL WHERE topic = $1", topic)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.RelayPending(ctx); err != nil {
		t.Fatal(err)
	}

	var deliveries atomic.Int32
	startConsumer(t, consumer.Config{Name: group, Topics: []string{topic}}, inbox.New(database), func(ctx context.Context, e cloudevent.Event) error {
		deliveries.Add(1)
		return applyEffect(ctx, group, e)
	})
	testkit.WaitFor(t, "both records consumed", func() bool { return readCommittedOffset(t, group, topic) == 2 })

	records := broker.ReadRecords(t, topic, 2)
	if kafkatest.ReadHeaders(records[0])[cloudevent.HeaderID] != kafkatest.ReadHeaders(records[1])[cloudevent.HeaderID] {
		t.Fatal("the relay did not publish the same event twice")
	}
	if got := countEffects(t, one, group); got != 1 || deliveries.Load() != 1 {
		t.Fatalf("effects = %d, handler runs = %d", got, deliveries.Load())
	}
	if got := countRows(t, one, "SELECT count(*) FROM inbox WHERE consumer = $1", group); got != 1 {
		t.Fatalf("inbox rows = %d", got)
	}
}

func TestTransientFailureIsRetriedAndRolledBackWithoutTheDeadLetterTopic(t *testing.T) {
	ctx := context.Background()
	const topic, group = "kura.it_retry.v1", "it-retry"
	createTopic(t, topic, 1)
	one := tenants.FindTenant(t, schemaOne)
	writeOutbox(ctx, t, one, buildMessage(topic, "a", 1))
	if err := newRelay(t, one, newProducer(t)).RelayPending(ctx); err != nil {
		t.Fatal(err)
	}

	var attempts atomic.Int32
	startConsumer(t, consumer.Config{Name: group, Topics: []string{topic}, MaxAttempts: 5, InitialBackoff: 10e6}, inbox.New(database),
		func(ctx context.Context, e cloudevent.Event) error {
			if err := applyEffect(ctx, group, e); err != nil {
				return err
			}
			if attempts.Add(1) < 3 {
				return errors.New("read model locked")
			}
			return nil
		})
	testkit.WaitFor(t, "committed offset", func() bool { return readCommittedOffset(t, group, topic) == 1 })

	if attempts.Load() != 3 || countEffects(t, one, group) != 1 {
		t.Fatalf("attempts = %d, effects = %d", attempts.Load(), countEffects(t, one, group))
	}
	if entries := listDeadLetters(t, newDeadLetterTool(t), group); len(entries) != 0 {
		t.Fatalf("dead letters = %+v", entries)
	}
}

func TestDeadLetterReplayReprocessesOnlyForTheGroupThatFailed(t *testing.T) {
	ctx := context.Background()
	const topic, failing, healthy = "kura.it_replay.v1", "it-replay-failing", "it-replay-healthy"
	createTopic(t, topic, 1)
	one := tenants.FindTenant(t, schemaOne)
	writeOutbox(ctx, t, one, buildMessage(topic, "a", 1), buildMessage(topic, "a", 2))
	if err := newRelay(t, one, newProducer(t)).RelayPending(ctx); err != nil {
		t.Fatal(err)
	}

	var broken atomic.Bool
	broken.Store(true)
	startConsumer(t, consumer.Config{Name: failing, Topics: []string{topic}, MaxAttempts: 2, InitialBackoff: 10e6}, inbox.New(database),
		func(ctx context.Context, e cloudevent.Event) error {
			if e.AggregateVersion == 1 && broken.Load() {
				return errors.New("projection rejected")
			}
			return applyEffect(ctx, failing, e)
		})
	startConsumer(t, consumer.Config{Name: healthy, Topics: []string{topic}}, inbox.New(database), func(ctx context.Context, e cloudevent.Event) error {
		return applyEffect(ctx, healthy, e)
	})
	tool := newDeadLetterTool(t)
	testkit.WaitFor(t, "first dead letter", func() bool { return len(listDeadLetters(t, tool, failing)) == 1 })
	testkit.WaitFor(t, "healthy group", func() bool { return countEffects(t, one, healthy) == 2 })

	entry := listDeadLetters(t, tool, failing)[0]
	expect(t, entry.OriginTopic == topic && entry.Reason == "projection rejected" && entry.Attempts == "2" && entry.TenantID == one.ID.String() && entry.ReplayCount == 0, "entry = %+v", entry)
	expect(t, countEffects(t, one, failing) == 1, "failing group effects = %d", countEffects(t, one, failing))

	replayed, err := tool.Replay(ctx, failing)
	expect(t, err == nil && replayed == 1, "replay while broken: %d, %v", replayed, err)
	testkit.WaitFor(t, "second dead letter", func() bool { return len(listDeadLetters(t, tool, failing)) == 2 })
	again := listDeadLetters(t, tool, failing)[1]
	expect(t, again.OriginTopic == topic && again.ReplayCount == 1 && again.EventID == entry.EventID, "dead letter of the replay = %+v", again)

	broken.Store(false)
	replayed, err = tool.Replay(ctx, failing, entry.EventID)
	expect(t, err == nil && replayed == 2, "replay by event id: %d, %v", replayed, err)
	testkit.WaitFor(t, "reprocessed", func() bool { return countEffects(t, one, failing) == 2 })
	testkit.WaitFor(t, "retry topic committed", func() bool {
		return readCommittedOffset(t, failing, consumer.BuildRetryTopic(failing)) == 3
	})
	expect(t, countEffects(t, one, failing) == 2, "failing group effects after replay = %d", countEffects(t, one, failing))
	expect(t, countEffects(t, one, healthy) == 2, "healthy group saw the replay: %d effects", countEffects(t, one, healthy))

	purged, err := tool.Purge(ctx, failing)
	expect(t, err == nil && purged == 2, "purge: %d, %v", purged, err)
	expect(t, len(listDeadLetters(t, tool, failing)) == 0, "entries left after purge")
	replayed, err = tool.Replay(ctx, failing)
	expect(t, err == nil && replayed == 0, "replay after purge: %d, %v", replayed, err)
}

func expect(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Fatalf(format, args...)
	}
}

func TestEventWithoutAKnownTenantIsQuarantinedInTheDeadLetterTopic(t *testing.T) {
	ctx := context.Background()
	const topic, group = "kura.it_quarantine.v1", "it-quarantine"
	createTopic(t, topic, 1)
	producer := newProducer(t)
	m := buildMessage(topic, "a", 1)
	m.ID, m.TenantID = ids.NewV7(), ids.NewV7()
	record, err := cloudevent.BuildRecord("/kura", m)
	if err != nil {
		t.Fatal(err)
	}
	if err := producer.ProduceSync(ctx, record).FirstErr(); err != nil {
		t.Fatal(err)
	}
	var handled atomic.Int32
	startConsumer(t, consumer.Config{Name: group, Topics: []string{topic}}, inbox.New(database), func(context.Context, cloudevent.Event) error {
		handled.Add(1)
		return nil
	})
	tool := newDeadLetterTool(t)
	testkit.WaitFor(t, "dead letter", func() bool { return len(listDeadLetters(t, tool, group)) == 1 })

	if entry := listDeadLetters(t, tool, group)[0]; entry.Attempts != "1" || handled.Load() != 0 {
		t.Fatalf("entry = %+v, handled = %d", entry, handled.Load())
	}
}

func TestQuarantinedOutboxMessageFreesItsKeyUntilRequeued(t *testing.T) {
	ctx := context.Background()
	const topic = "kura.it_poison_outbox.v1"
	createTopic(t, topic, 1)
	two := tenants.FindTenant(t, schemaTwo)
	broken := buildMessage(topic, "q", 1)
	broken.EventType = "kura.account.Changed"
	writeOutbox(ctx, t, two, broken, buildMessage(topic, "q", 2))
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DELETE FROM "+schemaTwo+".outbox WHERE topic = $1", topic); err != nil {
			t.Error(err)
		}
	})
	r, err := relay.New(relay.NewPostgresSource(database, two), newProducer(t), relay.Config{Source: "/kura", MaxAttempts: 2, Logger: quiet})
	if err != nil {
		t.Fatal(err)
	}

	for range 3 {
		_ = r.RelayPending(ctx)
	}

	records := broker.ReadRecords(t, topic, 1)
	if string(records[0].Value) != "q@2" {
		t.Fatalf("published = %s", records[0].Value)
	}
	var backlog outbox.Backlog
	err = database.InTx(tenancy.WithTenant(ctx, two), func(ctx context.Context, tx pgx.Tx) error {
		backlog, err = outbox.CountBacklog(ctx, tx, 2)
		return err
	})
	if err != nil || backlog.Quarantined != 1 {
		t.Fatalf("backlog = %+v, err = %v", backlog, err)
	}
	requeued, err := relay.Requeue(ctx, database, two, 2)
	if err != nil || requeued != 1 {
		t.Fatalf("requeued = %d, err = %v", requeued, err)
	}
	attempts := countRows(t, two, "SELECT attempts FROM outbox WHERE event_type = $1", broken.EventType)
	if attempts != 0 {
		t.Fatalf("attempts after requeue = %d", attempts)
	}
}
