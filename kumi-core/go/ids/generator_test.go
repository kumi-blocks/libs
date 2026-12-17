package ids

import (
	"bytes"
	"sync"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

func TestGeneratedIDsAreVersion7WithRFCVariant(t *testing.T) {
	g := NewGenerator(clock.System())
	for range 1000 {
		u := g.MustNewV7()
		if u.Version() != 7 {
			t.Fatalf("version = %d", u.Version())
		}
		if u[8]&0xC0 != 0x80 {
			t.Fatalf("variant bits = %08b", u[8])
		}
	}
}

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

func TestTimeIsRecoveredFromID(t *testing.T) {
	at := time.UnixMilli(1_765_000_000_123).UTC()
	u := NewGenerator(clock.NewFake(at)).MustNewV7()
	if !u.Time().Equal(at) {
		t.Fatalf("time = %v, want %v", u.Time(), at)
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

func TestParseRoundTripAndRejection(t *testing.T) {
	u := NewV7()
	parsed, err := ParseV7(u.String())
	if err != nil || parsed != u {
		t.Fatalf("round trip failed: %v %s", err, parsed)
	}
	for _, bad := range []string{"", "not-a-uuid", "017f22e2-79b0-4cc3-98c4-dc0c0c07398f", "017f22e279b07cc398c4dc0c0c07398f"} {
		if _, err := ParseV7(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}
