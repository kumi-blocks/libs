package catalog

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
)

// Fact is one change of an aggregate, with its payload for each major version the product publishes.
type Fact struct {
	Aggregate        string
	Fact             string
	AggregateID      string
	AggregateVersion int64
	Headers          map[string]string
	// Payloads maps each major to a value encoded with encoding/json; use json.RawMessage for encoded bytes.
	Payloads map[int]any
}

// BuildMessages returns one outbox message per major of the fact that is still published at now: the current
// one and the deprecated ones inside the coexistence window. Each message is a distinct event with its own id.
func (c Catalog) BuildMessages(now time.Time, f Fact) ([]outbox.Message, error) {
	var messages []outbox.Message
	expected := map[int]bool{}
	for _, t := range c.Types {
		if t.Aggregate != f.Aggregate || t.Fact != f.Fact {
			continue
		}
		name := c.BuildTypeName(t)
		expected[t.Major] = t.isPublishedAt(now)
		if !expected[t.Major] {
			continue
		}
		payload, ok := f.Payloads[t.Major]
		if !ok {
			return nil, fmt.Errorf("%w: no payload for %s", ErrInvalidCatalog, name)
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("catalog: encode %s: %w", name, err)
		}
		messages = append(messages, outbox.Message{
			ID:               ids.NewV7(),
			AggregateType:    f.Aggregate,
			AggregateID:      f.AggregateID,
			AggregateVersion: f.AggregateVersion,
			EventType:        name,
			Topic:            t.Topic,
			Headers:          maps.Clone(f.Headers),
			Payload:          encoded,
		})
	}
	if len(expected) == 0 {
		return nil, fmt.Errorf("%w: no type for %s.%s.%s", ErrInvalidCatalog, c.Product, f.Aggregate, f.Fact)
	}
	for _, major := range slices.Sorted(maps.Keys(f.Payloads)) {
		if !expected[major] {
			return nil, fmt.Errorf("%w: %s.%s.%s.%s is not published", ErrInvalidCatalog, c.Product, f.Aggregate, f.Fact, formatMajor(major))
		}
	}
	return messages, nil
}
