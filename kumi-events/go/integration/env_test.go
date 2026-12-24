//go:build integration

package integration_test

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	storepg "github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/kafkatest"
	"github.com/kumi-blocks/libs/kumi-testkit/go/pgtest"
	"github.com/kumi-blocks/libs/kumi-testkit/go/tenanttest"
	"github.com/testcontainers/testcontainers-go/modules/redpanda"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
	"github.com/kumi-blocks/libs/kumi-events/go/erasure"
	"github.com/kumi-blocks/libs/kumi-events/go/inbox"
	"github.com/kumi-blocks/libs/kumi-events/go/relay"
)

const sharedSchema = "events_it"

var (
	broker   *kafkatest.Broker
	brokers  []string
	appURL   string
	database *storepg.DB
	admin    *pgxpool.Pool
	spans    = tracetest.NewSpanRecorder()
	tenants  *tenanttest.Fixture
	resolver tenancy.Resolver

	tenantOne, tenantTwo tenancy.Tenant
)

var quiet = slog.New(slog.DiscardHandler)

func TestMain(m *testing.M) {
	os.Exit(testkit.Run(m, setUp))
}

func setUp(ctx context.Context, teardown *testkit.Teardown) error {
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))

	var err error
	tenants = tenanttest.NewFixture("kura", 2)
	tenantOne, tenantTwo = tenants.Tenants[0], tenants.Tenants[1]
	if resolver, err = tenants.BuildGate(); err != nil {
		return err
	}
	if broker, err = kafkatest.Start(ctx, redpanda.WithAutoCreateTopics()); err != nil {
		return err
	}
	teardown.Add(broker.Terminate)
	brokers = broker.Seeds

	server, err := pgtest.Start(ctx)
	if err != nil {
		return err
	}
	teardown.Add(server.Terminate)
	if err = migrate(ctx, server.Database); err != nil {
		return err
	}
	if admin, err = pgxpool.New(ctx, server.AdminURL); err != nil {
		return err
	}
	teardown.Add(admin.Close)
	appURL = server.AppURL
	pool, err := pgxpool.New(ctx, appURL)
	if err != nil {
		return err
	}
	teardown.Add(pool.Close)
	database = storepg.NewDB(pool, storepg.WithSchema(sharedSchema))
	return nil
}

func migrate(ctx context.Context, db pgtest.Database) error {
	dir, err := exec.CommandContext(ctx, "go", "list", "-m", "-f", "{{.Dir}}", "github.com/kumi-blocks/libs/kumi-store/go").Output()
	if err != nil {
		return fmt.Errorf("locate kumi-store: %w", err)
	}
	schema, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(dir)), "outbox", "schema.sql"))
	if err != nil {
		return err
	}
	return db.CreateTenantSchemas(ctx, []string{sharedSchema}, string(schema), inbox.Schema, effectsDDL, erasure.Schema, erasureDDL)
}

const effectsDDL = `CREATE TABLE effects (
    tenant_id uuid NOT NULL DEFAULT current_setting('kumi.tenant_id')::uuid,
    consumer  text NOT NULL,
    event_id  uuid NOT NULL,
    value     text NOT NULL
)`

func createTopic(t *testing.T, name string, partitions int32) {
	t.Helper()
	if err := broker.CreateTopics(context.Background(), partitions, name); err != nil {
		t.Fatal(err)
	}
}

func newProducer(t *testing.T) *kgo.Client {
	t.Helper()
	producer, err := relay.NewProducer(brokers, kgo.AllowAutoTopicCreation())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(producer.Close)
	return producer
}

func newRelay(t *testing.T, tenant tenancy.Tenant, producer relay.Producer) *relay.Relay {
	t.Helper()
	r, err := relay.New(relay.NewPostgresSource(database, tenant), producer, relay.Config{Source: "/kura", Logger: quiet})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func writeOutbox(ctx context.Context, t *testing.T, tenant tenancy.Tenant, messages ...outbox.Message) {
	t.Helper()
	err := database.InTx(tenancy.WithTenant(ctx, tenant), func(ctx context.Context, tx pgx.Tx) error {
		return outbox.Write(ctx, tx, messages...)
	})
	if err != nil {
		t.Fatal(err)
	}
}

type recorder struct {
	mu     sync.Mutex
	values []string
}

func (r *recorder) record(value string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values = append(r.values, value)
}

func (r *recorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.values...)
}

func startConsumer(t *testing.T, cfg consumer.Config, deduper consumer.Deduper, handler consumer.Handler) (stop func()) {
	t.Helper()
	cfg.Brokers, cfg.Tenants, cfg.Logger = brokers, resolver, quiet
	c, err := consumer.New(cfg, deduper, handler)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	stop = sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	return stop
}

func readCommittedOffset(t *testing.T, group, topic string) int64 {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	offsets, err := kadm.NewClient(client).FetchOffsets(context.Background(), group)
	if err != nil {
		t.Fatal(err)
	}
	var committed int64
	for _, offset := range offsets[topic] {
		committed += max(offset.At, 0)
	}
	return committed
}
