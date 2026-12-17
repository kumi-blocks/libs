package consumer

import (
	"context"
	"sync"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

// Deduper runs effect at most once per consumer and event. A durable implementation records the event
// in the same transaction as the effect, handing that transaction to effect through ctx.
type Deduper interface {
	ProcessOnce(ctx context.Context, consumer string, eventID ids.UUID, effect func(context.Context) error) (duplicate bool, err error)
}

type dedupKey struct {
	consumer string
	eventID  ids.UUID
}

// MemoryDeduper forgets everything on restart and never expires entries; use it in tests only.
type MemoryDeduper struct {
	mu      sync.Mutex
	done    map[dedupKey]bool
	running map[dedupKey]chan struct{}
}

var _ Deduper = (*MemoryDeduper)(nil)

func NewMemoryDeduper() *MemoryDeduper {
	return &MemoryDeduper{done: map[dedupKey]bool{}, running: map[dedupKey]chan struct{}{}}
}

func (d *MemoryDeduper) ProcessOnce(ctx context.Context, consumer string, eventID ids.UUID, effect func(context.Context) error) (bool, error) {
	key := dedupKey{consumer: consumer, eventID: eventID}
	for {
		d.mu.Lock()
		if d.done[key] {
			d.mu.Unlock()
			return true, nil
		}
		other, busy := d.running[key]
		if !busy {
			break
		}
		d.mu.Unlock()
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-other:
		}
	}
	finished := make(chan struct{})
	d.running[key] = finished
	d.mu.Unlock()

	succeeded := false
	defer func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if succeeded {
			d.done[key] = true
		}
		delete(d.running, key)
		close(finished)
	}()
	if err := effect(ctx); err != nil {
		return false, err
	}
	succeeded = true
	return false, nil
}
