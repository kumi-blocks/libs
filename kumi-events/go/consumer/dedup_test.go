package consumer

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

func TestMemoryDeduperRunsConcurrentDeliveriesOfOneEventOnce(t *testing.T) {
	deduper := NewMemoryDeduper()
	eventID := ids.NewV7()
	var effects, duplicates atomic.Int32
	var wg sync.WaitGroup

	for range 20 {
		wg.Go(func() {
			duplicate, err := deduper.ProcessOnce(context.Background(), "projector", eventID, func(context.Context) error {
				time.Sleep(10 * time.Millisecond)
				effects.Add(1)
				return nil
			})
			if err != nil {
				t.Error(err)
			}
			if duplicate {
				duplicates.Add(1)
			}
		})
	}
	wg.Wait()

	if effects.Load() != 1 || duplicates.Load() != 19 {
		t.Fatalf("effects = %d, duplicates = %d", effects.Load(), duplicates.Load())
	}
}

func TestMemoryDeduperForgetsFailedEffects(t *testing.T) {
	deduper := NewMemoryDeduper()
	eventID := ids.NewV7()
	boom := errors.New("boom")

	if _, err := deduper.ProcessOnce(context.Background(), "projector", eventID, func(context.Context) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	ran := false
	duplicate, err := deduper.ProcessOnce(context.Background(), "projector", eventID, func(context.Context) error { ran = true; return nil })

	if err != nil || duplicate || !ran {
		t.Fatalf("duplicate = %v, ran = %v, err = %v", duplicate, ran, err)
	}
}

func TestMemoryDeduperSeparatesConsumers(t *testing.T) {
	deduper := NewMemoryDeduper()
	eventID := ids.NewV7()
	effects := 0
	effect := func(context.Context) error { effects++; return nil }

	for _, name := range []string{"projector", "notifier"} {
		if _, err := deduper.ProcessOnce(context.Background(), name, eventID, effect); err != nil {
			t.Fatal(err)
		}
	}

	if effects != 2 {
		t.Fatalf("effects = %d", effects)
	}
}

func TestMemoryDeduperStopsWaitingWhenContextIsCancelled(t *testing.T) {
	deduper := NewMemoryDeduper()
	eventID := ids.NewV7()
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := deduper.ProcessOnce(context.Background(), "projector", eventID, func(context.Context) error {
			close(started)
			<-release
			return nil
		})
		done <- err
	}()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := deduper.ProcessOnce(ctx, "projector", eventID, func(context.Context) error { return nil })
	close(release)

	if !errors.Is(err, context.Canceled) || <-done != nil {
		t.Fatalf("err = %v", err)
	}
}
