//go:build integration

package integration_test

import (
	"context"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-testkit/go/kafkatest"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/redpanda"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
	"github.com/kumi-blocks/libs/kumi-events/go/relay"

	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const (
	brokerDowntime     = 20 * time.Second
	idleAfterRestart   = 30 * time.Second
	restartWaitTimeout = 90 * time.Second
	injectedMarker     = "# Injected by testcontainers"
	redpandaConfig     = "/etc/redpanda/redpanda.yaml"
)

type restartableBroker struct {
	container *redpanda.Container
	seeds     []string
}

func startRestartableBroker(ctx context.Context, t *testing.T) *restartableBroker {
	t.Helper()
	port := findFreePort(t)
	ctr, err := redpanda.Run(ctx, kafkatest.Image, testcontainers.WithHostConfigModifier(func(hc *container.HostConfig) {
		hc.PortBindings = network.PortMap{
			network.MustParsePort("9092/tcp"): {{HostPort: strconv.Itoa(port)}},
		}
	}))
	t.Cleanup(func() {
		if terminateErr := testcontainers.TerminateContainer(ctr); terminateErr != nil {
			t.Logf("terminate redpanda: %v", terminateErr)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	seed, err := ctr.KafkaSeedBroker(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return &restartableBroker{container: ctr, seeds: []string{seed}}
}

func (b *restartableBroker) restart(ctx context.Context, t *testing.T, downtime time.Duration) {
	t.Helper()
	b.stop(ctx, t)
	time.Sleep(downtime)
	b.start(ctx, t)
}

func (b *restartableBroker) stop(ctx context.Context, t *testing.T) {
	t.Helper()
	stopTimeout := 10 * time.Second
	if err := b.container.Stop(ctx, &stopTimeout); err != nil {
		t.Fatal(err)
	}
}

func (b *restartableBroker) start(ctx context.Context, t *testing.T) {
	t.Helper()
	if err := b.container.Start(ctx); err != nil {
		t.Fatal(err)
	}
	script := "grep -q '" + injectedMarker + "' " + redpandaConfig + " || echo '" + injectedMarker + "' >> " + redpandaConfig
	if code, _, err := b.container.Exec(ctx, []string{"sh", "-c", script}); err != nil || code != 0 {
		t.Fatalf("mark redpanda config: code %d, %v", code, err)
	}
}

func (b *restartableBroker) createTopics(ctx context.Context, t *testing.T, topic, group string, partitions int32) {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(b.seeds...))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	responses, err := kadm.NewClient(client).CreateTopics(ctx, partitions, 1, nil, topic, consumer.BuildRetryTopic(group), consumer.BuildDeadLetterTopic(group))
	if err == nil {
		err = responses.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
}

func findFreePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

func waitUntil(t *testing.T, what string, timeout time.Duration, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestConsumerResumesAfterTheBrokerRestarts(t *testing.T) {
	ctx := context.Background()
	const topic, group = "kumi.it.restart", "it-restart"
	b := startRestartableBroker(ctx, t)
	b.createTopics(ctx, t, topic, group, 3)
	one := tenantOne

	producer, err := relay.NewProducer(b.seeds)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(producer.Close)
	r, err := relay.New(relay.NewPostgresSource(database, one), producer, relay.Config{Source: "/kura", Logger: quiet})
	if err != nil {
		t.Fatal(err)
	}
	publish := func(from int64) {
		for version := from; version < from+6; version++ {
			writeOutbox(ctx, t, one, buildMessage(topic, "t-"+strconv.FormatInt(version, 10), 1))
		}
		waitUntil(t, "relay", restartWaitTimeout, func() bool { return r.RelayPending(ctx) == nil && countPendingIn(t, tenantOne, topic) == 0 })
	}

	var mu sync.Mutex
	handled := map[string]bool{}
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(handled)
	}
	c, err := consumer.New(consumer.Config{Name: group, Brokers: b.seeds, Topics: []string{topic}, Tenants: resolver, Logger: quiet},
		consumer.NewMemoryDeduper(), func(_ context.Context, e cloudevent.Event) error {
			mu.Lock()
			defer mu.Unlock()
			handled[e.ID.String()] = true
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- c.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		if runErr := <-done; runErr != nil {
			t.Error(runErr)
		}
	})

	publish(0)
	waitUntil(t, "events before restart", restartWaitTimeout, func() bool { return count() == 6 })

	b.restart(ctx, t, brokerDowntime)
	time.Sleep(idleAfterRestart)
	publish(6)

	waitUntil(t, "events after restart", restartWaitTimeout, func() bool { return count() == 12 })
}

func countPendingIn(t *testing.T, tenant tenancy.Tenant, topic string) int {
	t.Helper()
	var pending int
	query := "SELECT count(*) FROM " + sharedSchema + ".outbox WHERE tenant_id = $1 AND topic = $2 AND published_at IS NULL"
	if err := admin.QueryRow(context.Background(), query, tenant.ID, topic).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	return pending
}
