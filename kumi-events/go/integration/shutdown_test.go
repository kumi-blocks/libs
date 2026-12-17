//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/libs/kumi-events/go/relay"
)

type shutdownProducer struct {
	relay.Producer
	once     sync.Once
	shutdown context.CancelFunc
	stall    bool
}

func (p *shutdownProducer) ProduceSync(ctx context.Context, records ...*kgo.Record) kgo.ProduceResults {
	p.once.Do(p.shutdown)
	if !p.stall {
		return p.Producer.ProduceSync(ctx, records...)
	}
	<-ctx.Done()
	results := make(kgo.ProduceResults, 0, len(records))
	for _, r := range records {
		results = append(results, kgo.ProduceResult{Record: r, Err: ctx.Err()})
	}
	return results
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) readText() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newShutdownRelay(t *testing.T, tenant tenancy.Tenant, producer relay.Producer, drainTimeout time.Duration) (*relay.Relay, *syncBuffer) {
	t.Helper()
	logs := &syncBuffer{}
	r, err := relay.New(relay.NewPostgresSource(database, tenant), producer, relay.Config{
		Source:       "kumi/core-kura",
		DrainTimeout: drainTimeout,
		Logger:       slog.New(slog.NewTextHandler(logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return r, logs
}

type outboxState struct {
	pending, published, attempts int
}

func readOutboxState(t *testing.T, schema, topic string) outboxState {
	t.Helper()
	var s outboxState
	query := "SELECT count(*) FILTER (WHERE published_at IS NULL), count(*) FILTER (WHERE published_at IS NOT NULL), coalesce(sum(attempts), 0) FROM " + schema + ".outbox WHERE topic = $1"
	if err := admin.QueryRow(context.Background(), query, topic).Scan(&s.pending, &s.published, &s.attempts); err != nil {
		t.Fatal(err)
	}
	return s
}

func countTopicRecords(t *testing.T, topic string) int64 {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	offsets, err := kadm.NewClient(client).ListEndOffsets(context.Background(), topic)
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	offsets.Each(func(o kadm.ListedOffset) { total += o.Offset })
	return total
}

func TestShutdownMidBatchCommitsTheBatchWithoutDuplicatesOrErrorLog(t *testing.T) {
	const topic = "kumi.it.shutdown"
	createTopic(t, topic, 1)
	two := tenants.FindTenant(t, schemaTwo)
	writeOutbox(context.Background(), t, two, buildMessage(topic, "a", 1), buildMessage(topic, "a", 2), buildMessage(topic, "b", 1))
	ctx, shutdown := context.WithCancel(context.Background())
	defer shutdown()
	producer := newProducer(t)
	r, logs := newShutdownRelay(t, two, &shutdownProducer{Producer: producer, shutdown: shutdown}, 10*time.Second)

	if err := r.RelayPending(ctx); err != nil {
		t.Fatalf("err = %v", err)
	}
	if got := readOutboxState(t, two.Resources.Schema, topic); got != (outboxState{published: 3}) {
		t.Errorf("outbox = %+v", got)
	}
	if err := newRelay(t, two, producer).RelayPending(context.Background()); err != nil {
		t.Fatal(err)
	}

	if got := countTopicRecords(t, topic); got != 3 {
		t.Errorf("records on %s = %d, want 3", topic, got)
	}
	if strings.Contains(logs.readText(), "level=ERROR") || strings.Contains(logs.readText(), "level=WARN") {
		t.Errorf("logs = %s", logs.readText())
	}
	t.Logf("outbox = %+v, records on %s = %d, logs = %q", readOutboxState(t, two.Resources.Schema, topic), topic, countTopicRecords(t, topic), logs.readText())
}

func TestDrainTimeoutRollsTheBatchBackToPendingWithoutCountingAttempts(t *testing.T) {
	const topic = "kumi.it.drain"
	createTopic(t, topic, 1)
	two := tenants.FindTenant(t, schemaTwo)
	writeOutbox(context.Background(), t, two, buildMessage(topic, "a", 1), buildMessage(topic, "b", 1))
	ctx, shutdown := context.WithCancel(context.Background())
	defer shutdown()
	r, logs := newShutdownRelay(t, two, &shutdownProducer{Producer: newProducer(t), shutdown: shutdown, stall: true}, 200*time.Millisecond)

	if err := r.RelayPending(ctx); err != nil {
		t.Fatalf("err = %v", err)
	}

	if got := readOutboxState(t, two.Resources.Schema, topic); got != (outboxState{pending: 2}) {
		t.Errorf("outbox = %+v", got)
	}
	if !strings.Contains(logs.readText(), "level=WARN") || strings.Contains(logs.readText(), "level=ERROR") {
		t.Errorf("logs = %s", logs.readText())
	}
	t.Logf("outbox = %+v, logs = %q", readOutboxState(t, two.Resources.Schema, topic), logs.readText())
}
