package testkit

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"
)

const (
	waitTimeout  = 60 * time.Second
	waitInterval = 100 * time.Millisecond
)

// Teardown is safe for concurrent use: setups start containers in parallel goroutines that each register their step.
type Teardown struct {
	mu    sync.Mutex
	steps []func()
}

func (t *Teardown) Add(step func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.steps = append(t.steps, step)
}

func (t *Teardown) run() {
	t.mu.Lock()
	steps := slices.Clone(t.steps)
	t.mu.Unlock()
	for _, step := range slices.Backward(steps) {
		step()
	}
}

func Run(m *testing.M, setup func(ctx context.Context, teardown *Teardown) error) int {
	teardown := &Teardown{}
	defer teardown.run()
	if err := setup(context.Background(), teardown); err != nil {
		slog.Error("set up test environment", "error", err)
		return 1
	}
	return m.Run()
}

func WaitFor(t testing.TB, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(waitInterval)
	}
}
