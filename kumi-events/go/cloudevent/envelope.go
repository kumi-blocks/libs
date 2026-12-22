package cloudevent

import (
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/twmb/franz-go/pkg/kgo"
)

// Envelope is what a consumer needs to decide whether an event is for it. Type is the event type, never the topic: a
// replay arrives by the retry topic of the group. TenantID and Time are zero when the header is missing or malformed.
type Envelope struct {
	Type       string
	TenantID   ids.UUID
	Time       time.Time
	ByOperator bool
}

// ReadEnvelope reads those headers and nothing else; ParseRecord is what checks the event.
func ReadEnvelope(record *kgo.Record) Envelope {
	var envelope Envelope
	for _, h := range record.Headers {
		switch h.Key {
		case HeaderType:
			envelope.Type = string(h.Value)
		case HeaderTenantID:
			if id, err := ids.Parse(string(h.Value)); err == nil {
				envelope.TenantID = id
			}
		case HeaderTime:
			if at, err := time.Parse(time.RFC3339Nano, string(h.Value)); err == nil {
				envelope.Time = at
			}
		case HeaderOperator:
			envelope.ByOperator = string(h.Value) == OperatorValue
		}
	}
	return envelope
}
