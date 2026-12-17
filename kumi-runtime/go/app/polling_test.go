package app

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

func TestPollingLoopRunsUntilCancelledAndSurvivesErrors(t *testing.T) {
	var calls atomic.Int32
	loop := NewPollingLoop("relay", 5*time.Millisecond, slog.New(slog.DiscardHandler), func(context.Context) error {
		if calls.Add(1)%2 == 0 {
			return errors.New("transient")
		}
		return nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- loop.Run(ctx) }()
	waitFor(t, func() bool { return calls.Load() >= 4 })
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
