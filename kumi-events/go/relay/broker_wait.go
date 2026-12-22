package relay

import (
	"slices"
	"time"
)

const (
	minBrokerWait = time.Second
	maxBrokerWait = 10 * time.Second
	maxHeldKeys   = 10_000
)

// brokerWait is what a relay remembers of a broker that does not take its messages. Holding an aggregate leaves its
// messages in the outbox, in order and with their attempts, while the ones of the others are still fetched: the broker
// may be up with only some partitions down. From time to time a batch, the probe, tries the aggregates held the longest.
type brokerWait struct {
	held []string
	// probed are the aggregates released for the next batch, nil when it is not a probe.
	probed  []string
	retryAt time.Time
	delay   time.Duration
	// resting is set by a batch that published nothing, and stops every try until retryAt.
	resting bool
}

type triedBatch struct {
	aggregates []string
	waiting    []string
	published  int
}

func (w *brokerWait) isActive() bool { return w.resting || len(w.held) > 0 }

func (w *brokerWait) isResting(now time.Time) bool { return w.resting && now.Before(w.retryAt) }

func (w *brokerWait) isProbing() bool { return len(w.probed) > 0 }

func (w *brokerWait) startPass(now time.Time, limit int) {
	w.probed = nil
	if !now.Before(w.retryAt) {
		n := min(limit, len(w.held))
		w.probed, w.held = w.held[:n:n], w.held[n:]
	}
}

// recordBatch forgets the outage once a probe has no failure, since what it tried had waited the longest.
func (w *brokerWait) recordBatch(now time.Time, b triedBatch) {
	probed := w.probed
	w.probed = nil
	if len(b.waiting) == 0 {
		w.resting = false
		if len(probed) > 0 {
			*w = brokerWait{}
		}
		return
	}
	untried := slices.DeleteFunc(slices.Clone(probed), func(id string) bool { return slices.Contains(b.aggregates, id) })
	for _, id := range slices.Concat(untried, b.waiting) {
		if len(w.held) < maxHeldKeys {
			w.held = append(w.held, id)
		}
	}
	w.delay = min(max(2*w.delay, minBrokerWait), maxBrokerWait)
	w.retryAt = now.Add(w.delay)
	w.resting = b.published == 0
}
