package hashira

import (
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

type breakerState int

const (
	breakerClosed breakerState = iota
	breakerOpen
	breakerHalfOpen
)

func (s breakerState) String() string {
	switch s {
	case breakerOpen:
		return "open"
	case breakerHalfOpen:
		return "half_open"
	default:
		return "closed"
	}
}

// breaker opens after threshold consecutive failures, rejects calls for openFor, then lets one probe through.
type breaker struct {
	threshold int
	openFor   time.Duration
	clock     clock.Clock
	onChange  func(from, to breakerState)

	mu       sync.Mutex
	state    breakerState
	failures int
	openedAt time.Time
	probing  bool
}

func newBreaker(threshold int, openFor time.Duration, clk clock.Clock, onChange func(from, to breakerState)) *breaker {
	return &breaker{threshold: threshold, openFor: openFor, clock: clk, onChange: onChange}
}

func (b *breaker) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch b.state {
	case breakerClosed:
		return true
	case breakerOpen:
		if b.clock.Now().Sub(b.openedAt) < b.openFor {
			return false
		}
		b.transition(breakerHalfOpen)
	}
	if b.probing {
		return false
	}
	b.probing = true
	return true
}

func (b *breaker) recordSuccess() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures = 0
	b.probing = false
	b.transition(breakerClosed)
}

func (b *breaker) recordFailure() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures++
	b.probing = false
	if b.state == breakerHalfOpen || b.failures >= b.threshold {
		b.openedAt = b.clock.Now()
		b.transition(breakerOpen)
	}
}

func (b *breaker) readState() breakerState {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state
}

func (b *breaker) transition(to breakerState) {
	from := b.state
	b.state = to
	if from != to && b.onChange != nil {
		b.onChange(from, to)
	}
}
