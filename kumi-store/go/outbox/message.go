package outbox

import (
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

type Message struct {
	ID               ids.UUID
	TenantID         ids.UUID
	AggregateType    string
	AggregateID      string
	AggregateVersion int64
	EventType        string
	Topic            string
	Headers          map[string]string
	Payload          []byte
	CreatedAt        time.Time
	PublishedAt      *time.Time
	Attempts         int
	LastError        string
}
