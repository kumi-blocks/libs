package relay

import (
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
)

func TestBacklogsOfTheProcessAreSummedAndStaleOnesDropped(t *testing.T) {
	now := time.Now()
	oldest := now.Add(-time.Minute)
	older := now.Add(-3 * time.Minute)
	one, two, gone := &Relay{}, &Relay{}, &Relay{}
	observeBacklog(one, outbox.Backlog{Pending: 2, Quarantined: 1, OldestPending: &oldest}, now)
	observeBacklog(two, outbox.Backlog{Pending: 3, OldestPending: &older}, now)
	observeBacklog(gone, outbox.Backlog{Pending: 100}, now.Add(-staleAfter-time.Second))
	t.Cleanup(func() {
		backlogsMu.Lock()
		defer backlogsMu.Unlock()
		delete(backlogs, one)
		delete(backlogs, two)
	})

	totals := sumBacklogs(now)

	if totals.pending != 5 || totals.quarantined != 1 || totals.oldestPending != 3*time.Minute {
		t.Fatalf("totals = %+v", totals)
	}
	backlogsMu.Lock()
	_, kept := backlogs[gone]
	backlogsMu.Unlock()
	if kept {
		t.Fatal("stale backlog was kept")
	}
}

func TestOutboxesThatWaitForTheBrokerAreCountedUntilTheyPublish(t *testing.T) {
	now := time.Now()
	waiting, back, gone := &Relay{}, &Relay{}, &Relay{}
	observeWaiting(waiting, true, now)
	observeWaiting(back, true, now)
	observeWaiting(back, false, now)
	observeWaiting(gone, true, now.Add(-staleAfter-time.Second))
	t.Cleanup(func() { observeWaiting(waiting, false, now) })

	if totals := sumBacklogs(now); totals.waiting != 1 {
		t.Fatalf("totals = %+v", totals)
	}
}
