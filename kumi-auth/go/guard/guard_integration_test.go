//go:build integration

package guard

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"
	"github.com/kumi-blocks/libs/kumi-testkit/go/kafkatest"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/libs/kumi-auth/go/revocation"
	"github.com/kumi-blocks/libs/kumi-auth/go/rotation"
)

func TestARevokedTokenIsRefusedBeforeAndAfterTheStart(t *testing.T) {
	ctx := context.Background()
	broker, err := kafkatest.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(broker.Terminate)
	if err = broker.CreateTopics(ctx, 3, revocation.DefaultTopic, rotation.DefaultTopic); err != nil {
		t.Fatal(err)
	}
	producer, err := kgo.NewClient(kgo.SeedBrokers(broker.Seeds...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(producer.Close)
	revoke := func(tenantID ids.UUID) {
		rev := revocation.Revocation{TenantID: tenantID, NotBefore: time.Now().Add(time.Minute)}
		record := revocation.BuildRecord(revocation.DefaultTopic, ids.NewV7(), rev, revocation.EventType)
		if produceErr := producer.ProduceSync(ctx, record).FirstErr(); produceErr != nil {
			t.Fatal(produceErr)
		}
	}
	before, after, never := ids.NewV7(), ids.NewV7(), ids.NewV7()
	revoke(before)

	g, err := New(buildConfig(broker.Seeds...), quiet, WithKeySet(issuerKeys{authtest.Default()}))
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	stopped := make(chan error, 1)
	go func() { stopped <- g.Run(runCtx) }()
	server := newServer(t, g)
	testkit.WaitFor(t, "the guard to read the revocations", func() bool { return g.Ready(ctx) == nil })

	if got := post(server, before); got != http.StatusUnauthorized {
		t.Fatalf("revoked before the start: status = %d", got)
	}
	if got := post(server, after); got != http.StatusNoContent {
		t.Fatalf("not revoked yet: status = %d", got)
	}
	revoke(after)
	testkit.WaitFor(t, "the revocation to arrive", func() bool { return post(server, after) == http.StatusUnauthorized })
	if got := post(server, never); got != http.StatusNoContent {
		t.Fatalf("never revoked: status = %d", got)
	}
	cancel()
	select {
	case err = <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the guard did not stop with its context")
	}
}

func TestAReplicaWaitsForTheTopicOfTheRevocations(t *testing.T) {
	ctx := context.Background()
	broker, err := kafkatest.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(broker.Terminate)
	g, err := New(buildConfig(broker.Seeds...), quiet, WithKeySet(issuerKeys{authtest.Default()}))
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	stopped := make(chan error, 1)
	go func() { stopped <- g.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		if runErr := <-stopped; runErr != nil {
			t.Error(runErr)
		}
	})
	time.Sleep(3 * time.Second)
	if err = g.Ready(ctx); !errors.Is(err, revocation.ErrNotCaughtUp) || !strings.Contains(err.Error(), revocation.DefaultTopic) {
		t.Fatalf("without the topic: %v, want it not ready and the topic named", err)
	}
	if err = broker.CreateTopics(ctx, 3, revocation.DefaultTopic); err != nil {
		t.Fatal(err)
	}
	testkit.WaitFor(t, "the guard to read the topic once it exists", func() bool { return g.Ready(ctx) == nil })
}
