package kafkatest

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/redpanda"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

const (
	Image       = "redpandadata/redpanda:v26.3.2"
	readTimeout = 30 * time.Second
)

type Broker struct {
	Seeds     []string
	container *redpanda.Container
}

func Start(ctx context.Context, opts ...testcontainers.ContainerCustomizer) (*Broker, error) {
	container, err := redpanda.Run(ctx, Image, opts...)
	broker := &Broker{container: container}
	if err != nil {
		broker.Terminate()
		return nil, fmt.Errorf("start redpanda: %w", err)
	}
	seed, err := container.KafkaSeedBroker(ctx)
	if err != nil {
		broker.Terminate()
		return nil, err
	}
	broker.Seeds = []string{seed}
	return broker, nil
}

func (b *Broker) Terminate() {
	if err := testcontainers.TerminateContainer(b.container); err != nil {
		slog.Warn("terminate redpanda", "error", err)
	}
}

func (b *Broker) CreateTopics(ctx context.Context, partitions int32, topics ...string) error {
	client, err := kgo.NewClient(kgo.SeedBrokers(b.Seeds...))
	if err != nil {
		return err
	}
	defer client.Close()
	responses, err := kadm.NewClient(client).CreateTopics(ctx, partitions, 1, nil, topics...)
	if err != nil {
		return err
	}
	return responses.Error()
}

func (b *Broker) ReadRecords(t testing.TB, topic string, count int) []*kgo.Record {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(b.Seeds...), kgo.ConsumeTopics(topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	var records []*kgo.Record
	for len(records) < count {
		fetches := client.PollFetches(ctx)
		if ctx.Err() != nil {
			t.Fatalf("read %d of %d records from %s", len(records), count, topic)
		}
		records = append(records, fetches.Records()...)
	}
	return records
}
