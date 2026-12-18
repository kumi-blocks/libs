package ids

import (
	"bytes"
	"sync"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

func TestIDsAreStrictlyIncreasingWithinTheSameMillisecond(t *testing.T) {
	g := NewGenerator(clock.NewFake(time.UnixMilli(1_700_000_000_000)))
	prev := g.MustNewV7()
	for range maxCounter * 3 {
		next := g.MustNewV7()
		if bytes.Compare(prev[:], next[:]) >= 0 {
			t.Fatalf("not increasing: %s >= %s", prev, next)
		}
		prev = next
	}
}

func TestIDsStayMonotonicWhenClockGoesBackwards(t *testing.T) {
	fake := clock.NewFake(time.UnixMilli(1_700_000_000_000))
	g := NewGenerator(fake)
	first := g.MustNewV7()
	fake.Advance(-time.Hour)
	second := g.MustNewV7()
	if bytes.Compare(first[:], second[:]) >= 0 {
		t.Fatalf("not increasing after clock regression: %s >= %s", first, second)
	}
}

func TestConcurrentGenerationHasNoDuplicates(t *testing.T) {
	g := NewGenerator(clock.System())
	const workers, perWorker = 16, 2000
	var mu sync.Mutex
	seen := make(map[UUID]struct{}, workers*perWorker)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			local := make([]UUID, 0, perWorker)
			for range perWorker {
				local = append(local, g.MustNewV7())
			}
			mu.Lock()
			defer mu.Unlock()
			for _, u := range local {
				if _, dup := seen[u]; dup {
					t.Errorf("duplicate id %s", u)
				}
				seen[u] = struct{}{}
			}
		})
	}
	wg.Wait()
}
