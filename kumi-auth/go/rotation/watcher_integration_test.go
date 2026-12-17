//go:build integration

package rotation

import (
	"context"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/kafkatest"
	"github.com/twmb/franz-go/pkg/kgo"
)

func TestEveryWatcherRefreshesItsKeysOnAKeyRotatedEvent(t *testing.T) {
	ctx := context.Background()
	broker, err := kafkatest.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(broker.Terminate)
	if err := broker.CreateTopics(ctx, 3, DefaultTopic); err != nil {
		t.Fatal(err)
	}

	replicas := []*countingKeys{{}, {}}
	runCtx, cancel := context.WithCancel(ctx)
	stopped := make(chan error, len(replicas))
	for _, keys := range replicas {
		w, err := NewWatcher(WatcherConfig{Brokers: broker.Seeds, Logger: quiet}, keys)
		if err != nil {
			t.Fatal(err)
		}
		go func() { stopped <- w.Run(runCtx) }()
	}
	t.Cleanup(func() {
		cancel()
		for range replicas {
			if err := <-stopped; err != nil {
				t.Error(err)
			}
		}
	})

	producer := newProducer(t, broker.Seeds)
	tenantID := ids.NewV7()
	produce := func(eventType string) {
		if err := producer.ProduceSync(ctx, BuildRecord(DefaultTopic, ids.NewV7(), tenantID, eventType)).FirstErr(); err != nil {
			t.Fatal(err)
		}
	}
	testkit.WaitFor(t, "both replicas to invalidate", func() bool {
		produce("kagi.key.created.v1")
		produce(EventType + ".v1")
		return replicas[0].calls.Load() > 0 && replicas[1].calls.Load() > 0
	})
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
