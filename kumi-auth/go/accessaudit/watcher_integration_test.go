//go:build integration

package accessaudit

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/kafkatest"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

func TestWatcherFollowsTheSettingsKirokuPublishes(t *testing.T) {
	ctx := context.Background()
	broker, err := kafkatest.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(broker.Terminate)
	producer := newProducer(t, broker.Seeds)
	compact := "compact"
	created, err := kadm.NewClient(producer).CreateTopics(ctx, 1, 1, map[string]*string{"cleanup.policy": &compact}, SettingsTopic)
	if err == nil {
		err = created.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	produce := func(s Settings) {
		if err := producer.ProduceSync(ctx, BuildSettingsRecord(SettingsTopic, ids.NewV7(), s)).FirstErr(); err != nil {
			t.Fatal(err)
		}
	}
	for range 20 {
		produce(Settings{TenantID: ids.NewV7(), AccessReads: ReadsAll, Version: 1})
	}
	tenantA, tenantB := ids.NewV7(), ids.NewV7()

	first := startWatcher(t, broker.Seeds)
	testkit.WaitFor(t, "the watcher to catch up", func() bool { return first.Ready(ctx) == nil })
	if first.ReadPolicy(tenantA) != ReadsSensitive || first.ReadPolicy(tenantB) != ReadsSensitive {
		t.Fatal("tenants without settings must take the default")
	}

	produce(Settings{TenantID: tenantA, AccessReads: ReadsNone, Version: 1})
	testkit.WaitFor(t, "tenant A to stop recording reads", func() bool { return first.ReadPolicy(tenantA) == ReadsNone })
	produce(Settings{TenantID: tenantA, AccessReads: ReadsAll, Version: 2})
	testkit.WaitFor(t, "tenant A to record every read", func() bool { return first.ReadPolicy(tenantA) == ReadsAll })
	if first.ReadPolicy(tenantB) != ReadsSensitive {
		t.Fatal("tenant B must keep the default")
	}

	second := startWatcher(t, broker.Seeds)
	testkit.WaitFor(t, "a new replica to catch up", func() bool { return second.Ready(ctx) == nil })
	if second.ReadPolicy(tenantA) != ReadsAll || second.ReadPolicy(tenantB) != ReadsSensitive {
		t.Fatal("a ready replica must know every setting published before it started")
	}
}

func startWatcher(t *testing.T, seeds []string) *Watcher {
	t.Helper()
	w, err := NewWatcher(WatcherConfig{Brokers: seeds, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Ready(context.Background()); !errors.Is(err, ErrNotCaughtUp) {
		t.Fatalf("ready before Run: %v", err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- w.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-stopped; err != nil {
			t.Error(err)
		}
	})
	return w
}

func newProducer(t *testing.T, seeds []string) *kgo.Client {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(seeds...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client
}
