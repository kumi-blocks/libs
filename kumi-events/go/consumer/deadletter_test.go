package consumer

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

// boundedProducer refuses a record above limit bytes, as the client and the broker do.
type boundedProducer struct {
	limit   int
	records []*kgo.Record
	calls   int
}

func (p *boundedProducer) ProduceSync(_ context.Context, records ...*kgo.Record) kgo.ProduceResults {
	p.calls++
	record := records[0]
	size := len(record.Key) + len(record.Value)
	for _, h := range record.Headers {
		size += len(h.Key) + len(h.Value)
	}
	if size > p.limit {
		return kgo.ProduceResults{{Record: record, Err: kerr.MessageTooLarge}}
	}
	p.records = append(p.records, record)
	return kgo.ProduceResults{{Record: record}}
}

func TestADeadLetterThatDoesNotFitKeepsWhereItCameFrom(t *testing.T) {
	for name, change := range map[string]func(*kgo.Record){
		"value": func(r *kgo.Record) { r.Value = bytes.Repeat([]byte("v"), 1<<20) },
		"key":   func(r *kgo.Record) { r.Key = bytes.Repeat([]byte("k"), 1<<20) },
		"header": func(r *kgo.Record) {
			r.Headers = append(r.Headers, kgo.RecordHeader{Key: "x", Value: make([]byte, 1<<20)})
		},
	} {
		t.Run(name, func(t *testing.T) {
			record := buildRecord(t, tenantID)
			change(record)
			producer := &boundedProducer{limit: 8 << 10}
			w := NewDeadLetterWriter("projector", producer, slog.New(slog.DiscardHandler))
			if err := w.Write(context.Background(), record, errors.New(strings.Repeat("r", 1<<20)), 1); err != nil {
				t.Fatal(err)
			}
			if producer.calls != 2 || len(producer.records) != 1 {
				t.Fatalf("%d writes, %d dead letters", producer.calls, len(producer.records))
			}
			dead := producer.records[0]
			if dead.Topic != "projector.dlq" || dead.Key != nil || dead.Value != nil {
				t.Fatalf("dead letter = %s, %d bytes of key, %d of value", dead.Topic, len(dead.Key), len(dead.Value))
			}
			for key, want := range map[string]string{
				HeaderDeadLetterOmitted: "true", HeaderDeadLetterTopic: "kura.accounts", HeaderDeadLetterPartition: "3", HeaderDeadLetterOffset: "42",
				cloudevent.HeaderID: readHeader(record, cloudevent.HeaderID), cloudevent.HeaderTenantID: tenantID.String(),
			} {
				if got := readHeader(dead, key); got != want {
					t.Errorf("%s = %q, want %q", key, got, want)
				}
			}
		})
	}
}

func TestADeadLetterCountsByGroupAndLogsNoMessage(t *testing.T) {
	installMetricReader()
	var logs bytes.Buffer
	record := buildRecord(t, tenantID)
	record.Value = []byte("the message")
	w := NewDeadLetterWriter("counted", &fakeProducer{}, slog.New(slog.NewTextHandler(&logs, nil)))
	if err := w.Write(context.Background(), record, errors.New("refused"+strings.Repeat("r", 1<<20)), 1); err != nil {
		t.Fatal(err)
	}
	if logs.Len() > 4<<10 || strings.Contains(logs.String(), "the message") || !strings.Contains(logs.String(), "offset=42") {
		t.Fatalf("log of %d bytes: %.300s", logs.Len(), logs.String())
	}
	if got := readCounter(t, "kumi.events.dead_letters", "messaging.consumer.group.name")["counted"]; got != 1 {
		t.Fatalf("counted %d dead letters", got)
	}
}
