package registry

import (
	"errors"
	"fmt"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

// Extension is the state of one extension of a tenant (ADR 41): its limits and the periods it was on. AlwaysOn takes
// the place of Windows where the customer has no switch.
type Extension struct {
	Rate           *tenancy.Rate    `json:"rate"`
	ResourceLimits map[string]int64 `json:"resource_limits"`
	Windows        []Window         `json:"windows,omitzero"`
	AlwaysOn       bool             `json:"always_on,omitempty"`
}

// Window is a period an extension is on, From included and To excluded; a nil To is a window still open.
type Window struct {
	From time.Time  `json:"from"`
	To   *time.Time `json:"to,omitempty"`
}

func (w Window) Contains(at time.Time) bool {
	return !at.Before(w.From) && (w.To == nil || at.Before(*w.To))
}

// IsOn looks at every window, not only the last one: a switch takes effect 2 minutes after it is asked for, so the
// last window can still be in the future.
func (e Extension) IsOn(at time.Time) bool {
	if e.AlwaysOn {
		return true
	}
	_, ok := e.FindWindow(at)
	return ok
}

// FindWindow is the period that contains at; an extension that is always on has none.
func (e Extension) FindWindow(at time.Time) (Window, bool) {
	for _, w := range e.Windows {
		if w.Contains(at) {
			return w, true
		}
	}
	return Window{}, false
}

func (e Extension) validate() error {
	if e.AlwaysOn && len(e.Windows) > 0 {
		return errors.New("has both always_on and windows")
	}
	for i, w := range e.Windows {
		switch {
		case w.From.IsZero():
			return fmt.Errorf("window %d has no from", i)
		case w.To != nil && w.To.Before(w.From):
			return fmt.Errorf("window %d ends before it starts", i)
		case w.To == nil && i < len(e.Windows)-1:
			return fmt.Errorf("window %d is open and is not the last one", i)
		case i > 0 && w.From.Before(*e.Windows[i-1].To):
			return fmt.Errorf("window %d starts before the previous one ends", i)
		}
	}
	return nil
}

// Admits reports whether an event of the tenant that happened at the given instant is for the extension. In doubt it
// admits, since the mistake costs work and not data: an unknown tenant, a stale registry, a record without the
// extensions block or an event without a time (ADR 41 section 3). A tenant being erased is no doubt: it admits nothing,
// even with the registry stale, because the order to erase has no way back (ADR 44).
func (r *Registry) Admits(id ids.UUID, extension string, at time.Time) bool {
	r.mu.RLock()
	rec, ok := r.records[id]
	fresh := r.fresh
	r.mu.RUnlock()
	if rec.readErasureMode().ClosesEntry() {
		return false
	}
	if !ok || rec.Extensions == nil || at.IsZero() || (fresh != nil && fresh.isStale()) {
		return true
	}
	return rec.Extensions[extension].IsOn(at)
}
