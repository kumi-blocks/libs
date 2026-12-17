package revocation

import (
	"encoding/json"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/twmb/franz-go/pkg/kgo"
)

// BuildRecord is the record Kagi is expected to publish; tests and fakes use it.
func BuildRecord(topic string, eventID ids.UUID, rev Revocation, eventType string) *kgo.Record {
	value, err := json.Marshal(payload{
		TenantID:  rev.TenantID.String(),
		Subject:   rev.Subject,
		ClientID:  rev.ClientID,
		NotBefore: rev.NotBefore.UTC(),
	})
	if err != nil {
		panic(err)
	}
	header := func(k, v string) kgo.RecordHeader { return kgo.RecordHeader{Key: k, Value: []byte(v)} }
	return &kgo.Record{
		Topic: topic,
		Key:   []byte(rev.TenantID.String()),
		Value: value,
		Headers: []kgo.RecordHeader{
			header(cloudevent.HeaderSpecVersion, cloudevent.SpecVersion),
			header(cloudevent.HeaderID, eventID.String()),
			header(cloudevent.HeaderSource, cloudevent.BuildSource("kagi")),
			header(cloudevent.HeaderType, eventType),
			header(cloudevent.HeaderTime, time.Now().UTC().Format(time.RFC3339Nano)),
			header(cloudevent.HeaderTenantID, rev.TenantID.String()),
			header(cloudevent.HeaderContentType, cloudevent.DefaultContentType),
		},
	}
}
