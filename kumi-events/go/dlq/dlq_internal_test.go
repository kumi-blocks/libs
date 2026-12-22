package dlq

import (
	"testing"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
)

func buildDeadRecord(extra ...kgo.RecordHeader) *kgo.Record {
	headers := make([]kgo.RecordHeader, 0, 8+len(extra))
	headers = append(headers, []kgo.RecordHeader{
		{Key: cloudevent.HeaderID, Value: []byte("e-1")},
		{Key: cloudevent.HeaderType, Value: []byte("kura.hold.created.v1")},
		{Key: "traceparent", Value: []byte("00-x")},
		{Key: consumer.HeaderDeadLetterReason, Value: []byte("rejected")},
		{Key: consumer.HeaderDeadLetterAttempts, Value: []byte("5")},
		{Key: consumer.HeaderDeadLetterTopic, Value: []byte("kura.hold.v1")},
		{Key: consumer.HeaderDeadLetterPartition, Value: []byte("2")},
		{Key: consumer.HeaderDeadLetterOffset, Value: []byte("17")},
	}...)
	return &kgo.Record{Topic: "g.dlq", Partition: 1, Offset: 3, Key: []byte("t:h"), Value: []byte("v"), Headers: append(headers, extra...)}
}

func TestReplayKeepsTheEventAndItsOriginWithoutDeadLetterHeaders(t *testing.T) {
	replay := buildReplay(buildDeadRecord(kgo.RecordHeader{Key: consumer.HeaderReplayCount, Value: []byte("1")}), "g.retry")

	if replay.Topic != "g.retry" || string(replay.Key) != "t:h" || string(replay.Value) != "v" {
		t.Fatalf("replay = %+v", replay)
	}
	want := map[string]string{
		cloudevent.HeaderID:            "e-1",
		"traceparent":                  "00-x",
		consumer.HeaderOriginTopic:     "kura.hold.v1",
		consumer.HeaderOriginPartition: "2",
		consumer.HeaderOriginOffset:    "17",
		consumer.HeaderReplayCount:     "2",
	}
	got := map[string]string{}
	for _, h := range replay.Headers {
		if _, dup := got[h.Key]; dup {
			t.Fatalf("header %s twice", h.Key)
		}
		got[h.Key] = string(h.Value)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %q, want %q", key, got[key], value)
		}
	}
	if got[consumer.HeaderDeadLetterReason] != "" {
		t.Fatalf("dead letter header kept: %v", got)
	}
}

func TestReplaySkipsAnEntryWithoutItsMessage(t *testing.T) {
	omitted := buildDeadRecord(kgo.RecordHeader{Key: consumer.HeaderDeadLetterOmitted, Value: []byte("true")})
	kept := buildDeadRecord()
	if !buildEntry(omitted).MessageOmitted || buildEntry(kept).MessageOmitted {
		t.Fatal("the entry does not say whether it has its message")
	}
	if got := buildReplays([]*kgo.Record{omitted, kept}, "g.retry", nil); len(got) != 1 {
		t.Fatalf("%d replays, want the one with its message", len(got))
	}
	if got := buildReplays([]*kgo.Record{omitted, kept}, "g.retry", []string{"e-2"}); len(got) != 0 {
		t.Fatalf("%d replays of an event that is not there", len(got))
	}
}
