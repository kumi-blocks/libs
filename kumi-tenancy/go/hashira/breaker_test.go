package hashira

import (
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

func TestBreakerOpensAfterConsecutiveFailures(t *testing.T) {
	clk := clock.NewFake(epoch)
	var changes []string
	b := newBreaker(3, 10*time.Second, clk, func(from, to breakerState) { changes = append(changes, from.String()+">"+to.String()) })

	for range 2 {
		b.allow()
		b.recordFailure()
	}
	b.allow()
	b.recordSuccess()
	for range 2 {
		b.allow()
		b.recordFailure()
	}
	if b.readState() != breakerClosed {
		t.Fatal("a success must reset the failure count")
	}
	b.allow()
	b.recordFailure()
	if b.readState() != breakerOpen || b.allow() {
		t.Fatal("breaker must be open and reject calls")
	}

	clk.Advance(10 * time.Second)
	if !b.allow() {
		t.Fatal("breaker must let one probe through after openFor")
	}
	if b.allow() {
		t.Fatal("only one probe at a time while half open")
	}
	b.recordFailure()
	if b.readState() != breakerOpen {
		t.Fatal("a failed probe must reopen the breaker")
	}

	clk.Advance(10 * time.Second)
	b.allow()
	b.recordSuccess()
	if b.readState() != breakerClosed || !b.allow() {
		t.Fatal("a good probe must close the breaker")
	}
	want := []string{"closed>open", "open>half_open", "half_open>open", "open>half_open", "half_open>closed"}
	if len(changes) != len(want) {
		t.Fatalf("changes = %v, want %v", changes, want)
	}
	for i := range want {
		if changes[i] != want[i] {
			t.Fatalf("changes = %v, want %v", changes, want)
		}
	}
}
