package testkit

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
)

func TestTeardownRunsStepsInReverse(t *testing.T) {
	var order []int
	teardown := &Teardown{}
	for i := range 3 {
		teardown.Add(func() { order = append(order, i) })
	}
	teardown.run()
	if !slices.Equal(order, []int{2, 1, 0}) {
		t.Fatalf("order = %v", order)
	}
}

func TestTeardownAcceptsStepsFromConcurrentSetups(t *testing.T) {
	var ran atomic.Int32
	teardown := &Teardown{}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			teardown.Add(func() { ran.Add(1) })
		})
	}
	wg.Wait()
	teardown.run()
	if ran.Load() != 8 {
		t.Fatalf("ran = %d steps, want 8", ran.Load())
	}
}

func TestWaitForReturnsOnceDone(t *testing.T) {
	calls := 0
	WaitFor(t, "third call", func() bool {
		calls++
		return calls == 3
	})
	if calls != 3 {
		t.Fatalf("calls = %d", calls)
	}
}
