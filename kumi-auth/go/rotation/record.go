package rotation

import (
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/twmb/franz-go/pkg/kgo"
)

// BuildRecord is the record Kagi is expected to publish; tests and fakes use it.
func BuildRecord(topic string, eventID, tenantID ids.UUID, eventType string) *kgo.Record {
	header := func(k, v string) kgo.RecordHeader { return kgo.RecordHeader{Key: k, Value: []byte(v)} }
	return &kgo.Record{
		Topic: topic,
		Key:   []byte(tenantID.String()),
		Value: []byte(`{}`),
		Headers: []kgo.RecordHeader{
			header(cloudevent.HeaderSpecVersion, cloudevent.SpecVersion),
			header(cloudevent.HeaderID, eventID.String()),
			header(cloudevent.HeaderSource, cloudevent.BuildSource("kagi")),
			header(cloudevent.HeaderType, eventType),
			header(cloudevent.HeaderTime, time.Now().UTC().Format(time.RFC3339Nano)),
			header(cloudevent.HeaderTenantID, tenantID.String()),
			header(cloudevent.HeaderContentType, cloudevent.DefaultContentType),
		},
	}
}
