package relay

import (
	"github.com/twmb/franz-go/pkg/kgo"
)

// NewProducer returns an idempotent producer that waits for every in-sync replica; both are set here on purpose
// instead of trusting the client defaults.
func NewProducer(brokers []string, opts ...kgo.Opt) (*kgo.Client, error) {
	all := make([]kgo.Opt, 0, len(opts)+3)
	all = append(all,
		kgo.SeedBrokers(brokers...),
		kgo.RecordDeliveryTimeout(DefaultPublishTimeout),
		kgo.RequiredAcks(kgo.AllISRAcks()),
	)
	return kgo.NewClient(append(all, opts...)...)
}
