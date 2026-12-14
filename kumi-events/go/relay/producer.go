package relay

import (
	"github.com/twmb/franz-go/pkg/kgo"
)

func NewProducer(brokers []string, opts ...kgo.Opt) (*kgo.Client, error) {
	all := make([]kgo.Opt, 0, len(opts)+2)
	all = append(all, kgo.SeedBrokers(brokers...), kgo.RecordDeliveryTimeout(DefaultPublishTimeout))
	return kgo.NewClient(append(all, opts...)...)
}
