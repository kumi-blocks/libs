package testkit

import (
	"context"
	"log/slog"
	"slices"
	"testing"
	"time"
)

const (
	waitTimeout  = 60 * time.Second
	waitInterval = 100 * time.Millisecond
)

type Teardown struct {
	steps []func()
}

func (t *Teardown) Add(step func()) {
	t.steps = append(t.steps, step)
}

func (t *Teardown) run() {
	for _, step := range slices.Backward(t.steps) {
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
