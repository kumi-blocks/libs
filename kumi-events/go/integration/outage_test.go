//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	storepg "github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/outagetest"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
	"github.com/kumi-blocks/libs/kumi-events/go/inbox"
	"github.com/kumi-blocks/libs/kumi-events/go/relay"
)

const attemptsOfTopic = "SELECT COALESCE(sum(attempts), 0)::int FROM outbox WHERE topic = $1"

func TestTheOutboxOutlivesAnOutageOfTheBroker(t *testing.T) {
	ctx := context.Background()
	const topic, group = "kumi.it.broker_outage", "it-broker-outage"
	b := startRestartableBroker(ctx, t)
	b.createTopics(ctx, t, topic, group, 3)
	producer, err := relay.NewProducer(b.seeds)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(producer.Close)
	r, err := relay.New(relay.NewPostgresSource(database, tenantOne), producer, relay.Config{Source: "/kura", MaxAttempts: 2, Logger: quiet})
	if err != nil {
		t.Fatal(err)
	}
	writeOutbox(ctx, t, tenantOne, buildMessage(topic, "a", 1))
	waitUntil(t, "relay before the outage", restartWaitTimeout, func() bool {
		return r.RelayPending(ctx) == nil && countPendingIn(t, tenantOne, topic) == 0
	})

	b.stop(ctx, t)
	writeOutbox(ctx, t, tenantOne, buildMessage(topic, "a", 2), buildMessage(topic, "a", 3), buildMessage(topic, "b", 1))
	refused := 0
	waitUntil(t, "tries without a broker", restartWaitTimeout, func() bool {
		if err := r.RelayPending(ctx); err != nil {
			if !errors.Is(err, relay.ErrBrokerUnavailable) {
				t.Fatal(err)
			}
			refused++
		}
		return refused > 3
	})
	if spent := countRows(t, tenantOne, attemptsOfTopic, topic); spent != 0 || countPendingIn(t, tenantOne, topic) != 3 {
		t.Fatalf("%d attempts spent, %d pending", spent, countPendingIn(t, tenantOne, topic))
	}

	b.start(ctx, t)
	waitUntil(t, "relay after the outage", restartWaitTimeout, func() bool {
		_ = r.RelayPending(ctx)
		return countPendingIn(t, tenantOne, topic) == 0
	})
	if spent := countRows(t, tenantOne, attemptsOfTopic, topic); spent != 0 {
		t.Fatalf("%d attempts spent", spent)
	}
}

func TestAMessageTooLargeIsQuarantinedAndDoesNotHoldTheOthers(t *testing.T) {
	ctx := context.Background()
	const topic = "kumi.it.too_large"
	createTopic(t, topic, 1)
	large := buildMessage(topic, "a", 1)
	large.Payload = bytes.Repeat([]byte("x"), 3<<20)
	writeOutbox(ctx, t, tenantTwo, large, buildMessage(topic, "a", 2), buildMessage(topic, "b", 1))
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DELETE FROM "+sharedSchema+".outbox WHERE topic = $1", topic); err != nil {
			t.Error(err)
		}
	})
	r, err := relay.New(relay.NewPostgresSource(database, tenantTwo), newProducer(t), relay.Config{Source: "/kura", MaxAttempts: 2, Logger: quiet})
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if err := r.RelayPending(ctx); !errors.Is(err, kerr.MessageTooLarge) {
			t.Fatalf("err = %v", err)
		}
	}
	if err := r.RelayPending(ctx); err != nil {
		t.Fatal(err)
	}

	var values []string
	for _, record := range broker.ReadRecords(t, topic, 2) {
		values = append(values, string(record.Value))
	}
	if !slices.Equal(values, []string{"b@1", "a@2"}) {
		t.Fatalf("published = %v", values)
	}
}

func TestEventsOutliveAnOutageOfTheDatabaseAndARebalanceDuringIt(t *testing.T) {
	ctx := context.Background()
	const topic, group, events = "kumi.it.database_outage", "it-database-outage", 6
	createTopic(t, topic, 2)
	proxy, proxiedURL := outagetest.StartForURL(t, appURL)
	pool, err := pgxpool.New(ctx, proxiedURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	proxied := storepg.NewDB(pool, storepg.WithSchema(sharedSchema))

	tries := &recorder{}
	start := func(member string) {
		deduper := &recordingDeduper{Deduper: inbox.New(proxied), member: member, tries: tries}
		startConsumer(t, consumer.Config{
			Name: group, Topics: []string{topic}, MaxAttempts: 2, InitialBackoff: 10e6,
			ClientOptions: []kgo.Opt{kgo.RebalanceTimeout(5 * time.Second)},
		}, consumer.NewPatientDeduper(deduper, inbox.IsPassing, quiet), func(ctx context.Context, e cloudevent.Event) error {
			return applyEffect(ctx, group, e)
		})
	}
	publish := func(version int64) {
		for _, aggregate := range []string{"a", "b", "c"} {
			writeOutbox(ctx, t, tenantOne, buildMessage(topic, aggregate, version))
		}
		if err := newRelay(t, tenantOne, newProducer(t)).RelayPending(ctx); err != nil {
			t.Fatal(err)
		}
	}
	countTries := func(member string) (n int) {
		for _, tried := range tries.list() {
			if tried == member {
				n++
			}
		}
		return n
	}

	start("first")
	publish(1)
	testkit.WaitFor(t, "events before the outage", func() bool { return countEffects(t, tenantOne, group) == events/2 })
	proxy.Cut()
	before := countTries("first")
	publish(2)
	testkit.WaitFor(t, "the first member to wait", func() bool { return countTries("first") > before+3 })
	start("second")
	testkit.WaitFor(t, "the second member to take a partition", func() bool { return countTries("second") > 3 })
	if got := countEffects(t, tenantOne, group); got != events/2 {
		t.Fatalf("%d effects during the outage", got)
	}
	proxy.Restore()

	testkit.WaitFor(t, "every event applied and committed", func() bool {
		return countEffects(t, tenantOne, group) == events && readCommittedOffset(t, group, topic) == events
	})
	if entries := listDeadLetters(t, newDeadLetterTool(t), group); len(entries) != 0 {
		t.Fatalf("dead letters = %+v", entries)
	}
}

type recordingDeduper struct {
	consumer.Deduper
	member string
	tries  *recorder
}

func (d *recordingDeduper) ProcessOnce(ctx context.Context, name string, eventID ids.UUID, effect func(context.Context) error) (bool, error) {
	d.tries.record(d.member)
	return d.Deduper.ProcessOnce(ctx, name, eventID, effect)
}
