package consumer

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

const (
	DeadLetterSuffix = ".dlq"
	RetrySuffix      = ".retry"

	HeaderDeadLetterReason    = "kumi_dlq_reason"
	HeaderDeadLetterAttempts  = "kumi_dlq_attempts"
	HeaderDeadLetterConsumer  = "kumi_dlq_consumer"
	HeaderDeadLetterTopic     = "kumi_dlq_topic"
	HeaderDeadLetterPartition = "kumi_dlq_partition"
	HeaderDeadLetterOffset    = "kumi_dlq_offset"
	HeaderDeadLetterTime      = "kumi_dlq_time"
	// HeaderDeadLetterOmitted marks an entry without the message, which did not fit in the dead letter topic: the origin
	// headers say where it is.
	HeaderDeadLetterOmitted = "kumi_dlq_value_omitted"

	HeaderOriginTopic     = "kumi_origin_topic"
	HeaderOriginPartition = "kumi_origin_partition"
	HeaderOriginOffset    = "kumi_origin_offset"
	HeaderReplayCount     = "kumi_replay_count"

	deadLetterPrefix = "kumi_dlq_"
	maxReasonBytes   = 2048
	maxKeptHeader    = 255
)

// BuildDeadLetterTopic names the dead letter topic of a consumer group: failures stay with the group that had them.
func BuildDeadLetterTopic(group string) string {
	return group + DeadLetterSuffix
}

// BuildRetryTopic names the topic the group also reads, where replays from its dead letter topic land.
func BuildRetryTopic(group string) string {
	return group + RetrySuffix
}

// DeadLetterProducer is the part of a kgo.Client the writer uses.
type DeadLetterProducer interface {
	ProduceSync(ctx context.Context, records ...*kgo.Record) kgo.ProduceResults
}

// DeadLetterWriter writes to the dead letter topic of a group the records the group will never process. A Consumer has
// its own; it is exported for the consumers of topics that do not carry CloudEvents.
type DeadLetterWriter struct {
	group          string
	producer       DeadLetterProducer
	logger         *slog.Logger
	initialBackoff time.Duration
	maxBackoff     time.Duration
}

func NewDeadLetterWriter(group string, producer DeadLetterProducer, logger *slog.Logger) *DeadLetterWriter {
	return &DeadLetterWriter{group: group, producer: producer, logger: logger, initialBackoff: DefaultInitialBackoff, maxBackoff: DefaultMaxBackoff}
}

// Write returns only when the record is in the dead letter topic, or with an error when ctx ended: the offset of the
// record must not be committed before. It counts in kumi.events.dead_letters and logs where the record came from and the
// bounded cause, never the message.
func (w *DeadLetterWriter) Write(ctx context.Context, record *kgo.Record, cause error, attempts int) error {
	reason := buildReason(cause)
	dead := w.buildDeadLetter(ctx, record, reason, attempts)
	omitted := false
	for attempt := 1; ; attempt++ {
		err := w.producer.ProduceSync(ctx, dead).FirstErr()
		if err == nil {
			countDeadLetter(ctx, w.group)
			w.logger.ErrorContext(ctx, "event sent to dead letter topic", "topic", dead.Topic, "partition", record.Partition, "offset", record.Offset, "attempts", attempts, "error", reason)
			return nil
		}
		w.logger.ErrorContext(ctx, "dead letter publish failed", "topic", dead.Topic, "attempt", attempt, "error", err)
		if isTooLarge(err) && !omitted {
			dead, omitted = omitMessage(dead), true
			continue
		}
		if waitErr := wait(ctx, computeBackoff(w.initialBackoff, w.maxBackoff, attempt)); waitErr != nil {
			return waitErr
		}
	}
}

func isTooLarge(err error) bool {
	return errors.Is(err, kerr.MessageTooLarge) || errors.Is(err, kerr.RecordListTooLarge)
}

func buildReason(cause error) string {
	reason := cause.Error()
	return strings.ToValidUTF8(reason[:min(len(reason), maxReasonBytes)], "")
}

func (w *DeadLetterWriter) buildDeadLetter(ctx context.Context, record *kgo.Record, reason string, attempts int) *kgo.Record {
	origin := readOrigin(record)
	headers := slices.DeleteFunc(slices.Clone(record.Headers), func(h kgo.RecordHeader) bool {
		return strings.HasPrefix(h.Key, deadLetterPrefix) || isOriginHeader(h.Key)
	})
	for _, h := range [][2]string{
		{HeaderDeadLetterReason, reason},
		{HeaderDeadLetterAttempts, strconv.Itoa(attempts)},
		{HeaderDeadLetterConsumer, w.group},
		{HeaderDeadLetterTopic, origin.topic},
		{HeaderDeadLetterPartition, origin.partition},
		{HeaderDeadLetterOffset, origin.offset},
		{HeaderDeadLetterTime, time.Now().UTC().Format(time.RFC3339Nano)},
	} {
		headers = append(headers, kgo.RecordHeader{Key: h[0], Value: []byte(h[1])})
	}
	dead := &kgo.Record{Topic: BuildDeadLetterTopic(w.group), Key: record.Key, Value: record.Value, Headers: headers}
	cloudevent.InjectTrace(ctx, dead)
	return dead
}

// omitMessage keeps of a dead letter the headers that say what it was, where it came from and why it failed.
func omitMessage(dead *kgo.Record) *kgo.Record {
	headers := slices.DeleteFunc(slices.Clone(dead.Headers), func(h kgo.RecordHeader) bool {
		return !strings.HasPrefix(h.Key, deadLetterPrefix) && (!isEnvelopeHeader(h.Key) || len(h.Value) > maxKeptHeader)
	})
	headers = append(headers, kgo.RecordHeader{Key: HeaderDeadLetterOmitted, Value: []byte("true")})
	return &kgo.Record{Topic: dead.Topic, Headers: headers}
}

func isEnvelopeHeader(key string) bool {
	switch key {
	case cloudevent.HeaderID, cloudevent.HeaderType, cloudevent.HeaderTenantID, cloudevent.HeaderTime, HeaderReplayCount:
		return true
	}
	return false
}

type origin struct {
	topic     string
	partition string
	offset    string
}

// readOrigin returns where the event was first consumed, even when this record is a replay on the retry topic.
func readOrigin(record *kgo.Record) origin {
	found := origin{topic: record.Topic, partition: strconv.Itoa(int(record.Partition)), offset: strconv.FormatInt(record.Offset, 10)}
	for _, h := range record.Headers {
		switch h.Key {
		case HeaderOriginTopic:
			found.topic = string(h.Value)
		case HeaderOriginPartition:
			found.partition = string(h.Value)
		case HeaderOriginOffset:
			found.offset = string(h.Value)
		}
	}
	return found
}

func isOriginHeader(key string) bool {
	return key == HeaderOriginTopic || key == HeaderOriginPartition || key == HeaderOriginOffset
}
