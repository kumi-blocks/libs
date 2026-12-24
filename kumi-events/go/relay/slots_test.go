package relay_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
)

func TestSlowBrokerHoldsOnlyAFewConnectionsOfTheProcess(t *testing.T) {
	const relays, limit = 12, 5
	publishing, release := make(chan struct{}, relays), make(chan struct{})
	producer := &fakeProducer{onProduce: func(context.Context) error {
		publishing <- struct{}{}
		<-release
		return nil
	}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sources := make([]*memorySource, relays)
	var wg sync.WaitGroup
	for i := range sources {
		sources[i] = &memorySource{messages: []outbox.Message{buildMessage("a", 1)}}
		r := buildRelay(t, sources[i], producer, 10)
		wg.Go(func() {
			if err := r.RelayPending(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	for range limit {
		<-publishing
	}
	select {
	case <-publishing:
		t.Errorf("more than %d batches at once", limit)
	case <-time.After(100 * time.Millisecond):
	}

	cancel()
	// The relays that wait leave before the slots are free again.
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()

	published := 0
	for _, source := range sources {
		published += countPublished(source.messages)
	}
	if published != limit {
		t.Errorf("published = %d, want the %d batches in flight at the shutdown and no other", published, limit)
	}
}
