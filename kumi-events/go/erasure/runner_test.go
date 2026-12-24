package erasure

import (
	"testing"
	"time"
)

func TestTheEraserRestsLongerAfterASlowBatchAndNeverPastItsLease(t *testing.T) {
	for worked, want := range map[time.Duration]time.Duration{
		time.Millisecond:       DefaultPause,
		10 * time.Millisecond:  990 * time.Millisecond,
		statementTimeout:       leaseTime / 4,
		100 * statementTimeout: leaseTime / 4,
	} {
		if got := computeRest(worked, DefaultPause); got != want {
			t.Errorf("rest after %s = %s, want %s", worked, got, want)
		}
	}
}
