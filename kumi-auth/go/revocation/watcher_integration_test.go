//go:build integration

package revocation

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/kafkatest"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

func TestEveryWatcherRebuildsRevocationsFromTheLookback(t *testing.T) {
	ctx := context.Background()
	broker, err := kafkatest.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(broker.Terminate)
	if err := broker.CreateTopics(ctx, 3, DefaultTopic); err != nil {
		t.Fatal(err)
	}
	producer := newProducer(t, broker.Seeds)
	tenantID := ids.NewV7()
	produce := func(rev Revocation) {
		if err := producer.ProduceSync(ctx, BuildRecord(DefaultTopic, ids.NewV7(), rev, EventType)).FirstErr(); err != nil {
			t.Fatal(err)
		}
	}
	issuedAt := time.Now().Add(-time.Minute)
	produce(Revocation{TenantID: tenantID, Subject: "revoked-before-start", NotBefore: time.Now()})

	replicas := []*Registry{NewRegistry(DefaultLookback), NewRegistry(DefaultLookback)}
	runCtx, cancel := context.WithCancel(ctx)
	stopped := make(chan error, len(replicas))
	watchers := make([]*Watcher, 0, len(replicas))
	for _, registry := range replicas {
		w, err := NewWatcher(WatcherConfig{Brokers: broker.Seeds, Logger: quiet}, registry)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Ready(ctx); !errors.Is(err, ErrNotCaughtUp) {
			t.Fatalf("ready before Run: %v", err)
		}
		watchers = append(watchers, w)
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

	isRevoked := func(subject string) bool {
		claims := auth.Claims{TenantID: tenantID, Subject: subject, IssuedAt: issuedAt}
		return replicas[0].IsRevoked(claims) && replicas[1].IsRevoked(claims)
	}
	testkit.WaitFor(t, "both replicas to catch up with the lookback", func() bool {
		return watchers[0].Ready(ctx) == nil && watchers[1].Ready(ctx) == nil
	})
	if !isRevoked("revoked-before-start") {
		t.Fatal("a ready replica must know the revocation published before it started")
	}
	testkit.WaitFor(t, "both replicas to read a new revocation", func() bool {
		produce(Revocation{TenantID: tenantID, Subject: "revoked-after-start", NotBefore: time.Now()})
		return isRevoked("revoked-after-start")
	})
	if isRevoked("never-revoked") {
		t.Fatal("a subject without a revocation must stay valid")
	}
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
