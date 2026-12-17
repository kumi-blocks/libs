package testkit

import (
	"slices"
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
