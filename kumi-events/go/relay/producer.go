package relay

import (
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

// producerDeliveryTimeout is shorter than the time the relay waits for a batch, so a record fails with the cause the
// client saw and not only with a deadline.
const producerDeliveryTimeout = 8 * time.Second

// NewProducer returns an idempotent producer that waits for every in-sync replica; both are set here on purpose
// instead of trusting the client defaults. A record that got no answer fails after the timeout too, instead of holding
// the outbox until the broker is back: it is published again later, and the consumers skip the repeated event.
func NewProducer(brokers []string, opts ...kgo.Opt) (*kgo.Client, error) {
	all := make([]kgo.Opt, 0, len(opts)+4)
	all = append(all,
		kgo.SeedBrokers(brokers...),
		kgo.RecordDeliveryTimeout(producerDeliveryTimeout),
		kgo.AllowIdempotentProduceCancellation(),
		kgo.RequiredAcks(kgo.AllISRAcks()),
	)
	return kgo.NewClient(append(all, opts...)...)
}
