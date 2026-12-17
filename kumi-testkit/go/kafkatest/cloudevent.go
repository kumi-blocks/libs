package kafkatest

import (
	"testing"

	"github.com/twmb/franz-go/pkg/kgo"
)

type CloudEvent struct {
	Type        string
	TenantID    string
	AggregateID string
}

func ReadHeader(record *kgo.Record, key string) string {
	for _, header := range record.Headers {
		if header.Key == key {
			return string(header.Value)
		}
	}
	return ""
}

func ReadHeaders(record *kgo.Record) map[string]string {
	headers := make(map[string]string, len(record.Headers))
	for _, header := range record.Headers {
		headers[header.Key] = string(header.Value)
	}
	return headers
}

func AssertCloudEvent(t testing.TB, record *kgo.Record, want CloudEvent) {
	t.Helper()
	got := CloudEvent{
		Type:        ReadHeader(record, "ce_type"),
		TenantID:    ReadHeader(record, "ce_tenantid"),
		AggregateID: ReadHeader(record, "ce_subject"),
	}
	if got != want {
		t.Errorf("record %s at %s/%d: cloud event = %+v, want %+v", record.Key, record.Topic, record.Offset, got, want)
	}
	if key := want.TenantID + ":" + want.AggregateID; string(record.Key) != key {
		t.Errorf("record at %s/%d: key = %q, want %q", record.Topic, record.Offset, record.Key, key)
	}
}
