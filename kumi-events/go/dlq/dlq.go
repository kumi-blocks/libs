package dlq

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
)

const deadLetterPrefix = "kumi_dlq_"

// Entry is one event in the dead letter topic of a consumer group.
type Entry struct {
	Partition   int32
	Offset      int64
	EventID     string
	EventType   string
	TenantID    string
	OriginTopic string
	Reason      string
	Attempts    string
	FailedAt    string
	ReplayCount int
	// MessageOmitted is an entry whose message did not fit in the dead letter topic; it is only in the origin topic, and
	// Replay skips it.
	MessageOmitted bool
}

// Tool lists, replays and purges the dead letter topic of a consumer group.
type Tool struct {
	brokers []string
	opts    []kgo.Opt
	client  *kgo.Client
	admin   *kadm.Client
}

func New(brokers []string, opts ...kgo.Opt) (*Tool, error) {
	if len(brokers) == 0 {
		return nil, errors.New("dlq: brokers are required")
	}
	client, err := kgo.NewClient(append([]kgo.Opt{
		kgo.SeedBrokers(brokers...),
		kgo.RequiredAcks(kgo.AllISRAcks()),
	}, opts...)...)
	if err != nil {
		return nil, fmt.Errorf("dlq: client: %w", err)
	}
	return &Tool{brokers: brokers, opts: opts, client: client, admin: kadm.NewClient(client)}, nil
}

func (t *Tool) Close() {
	t.client.Close()
}

// List returns at most limit entries, oldest first per partition; limit <= 0 returns all of them.
func (t *Tool) List(ctx context.Context, group string, limit int) ([]Entry, error) {
	records, err := t.readAll(ctx, consumer.BuildDeadLetterTopic(group), limit)
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(records))
	for _, r := range records {
		entries = append(entries, buildEntry(r))
	}
	return entries, nil
}

// Replay republishes entries to the retry topic of the group, which only that group reads. With no event ids
// it replays every entry that has its message. The inbox of the group skips the ones that were applied in the meantime.
func (t *Tool) Replay(ctx context.Context, group string, eventIDs ...string) (int, error) {
	records, err := t.readAll(ctx, consumer.BuildDeadLetterTopic(group), 0)
	if err != nil {
		return 0, err
	}
	replays := buildReplays(records, consumer.BuildRetryTopic(group), eventIDs)
	if len(replays) == 0 {
		return 0, nil
	}
	if err := t.client.ProduceSync(ctx, replays...).FirstErr(); err != nil {
		return 0, fmt.Errorf("dlq: replay: %w", err)
	}
	return len(replays), nil
}

// Purge deletes everything that is in the dead letter topic of the group when it is called.
func (t *Tool) Purge(ctx context.Context, group string) (int64, error) {
	topic := consumer.BuildDeadLetterTopic(group)
	starts, ends, err := t.listOffsets(ctx, topic)
	if err != nil {
		return 0, err
	}
	var purged int64
	ends.Each(func(o kadm.ListedOffset) {
		if start, ok := starts.Lookup(topic, o.Partition); ok {
			purged += o.Offset - start.Offset
		}
	})
	if purged == 0 {
		return 0, nil
	}
	responses, err := t.admin.DeleteRecords(ctx, ends.Offsets())
	if err == nil {
		err = responses.Error()
	}
	if err != nil {
		return 0, fmt.Errorf("dlq: purge: %w", err)
	}
	return purged, nil
}

// listOffsets returns no offsets when the dead letter topic does not exist yet: nothing failed in that group.
func (t *Tool) listOffsets(ctx context.Context, topic string) (kadm.ListedOffsets, kadm.ListedOffsets, error) {
	starts, err := t.admin.ListStartOffsets(ctx, topic)
	if err == nil {
		err = starts.Error()
	}
	if errors.Is(err, kerr.UnknownTopicOrPartition) {
		return kadm.ListedOffsets{}, kadm.ListedOffsets{}, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("dlq: start offsets of %s: %w", topic, err)
	}
	ends, err := t.admin.ListEndOffsets(ctx, topic)
	if err == nil {
		err = ends.Error()
	}
	if err != nil {
		return nil, nil, fmt.Errorf("dlq: end offsets of %s: %w", topic, err)
	}
	return starts, ends, nil
}

// readAll reads the topic from its start to the end offsets seen when it is called.
func (t *Tool) readAll(ctx context.Context, topic string, limit int) ([]*kgo.Record, error) {
	starts, ends, err := t.listOffsets(ctx, topic)
	if err != nil {
		return nil, err
	}
	partitions := map[int32]kgo.Offset{}
	remaining := map[int32]int64{}
	ends.Each(func(o kadm.ListedOffset) {
		start, _ := starts.Lookup(topic, o.Partition)
		if o.Offset > start.Offset {
			partitions[o.Partition] = kgo.NewOffset().At(start.Offset)
			remaining[o.Partition] = o.Offset
		}
	})
	if len(partitions) == 0 {
		return nil, nil
	}
	reader, err := kgo.NewClient(append([]kgo.Opt{
		kgo.SeedBrokers(t.brokers...),
		kgo.ConsumePartitions(map[string]map[int32]kgo.Offset{topic: partitions}),
	}, t.opts...)...)
	if err != nil {
		return nil, fmt.Errorf("dlq: reader: %w", err)
	}
	defer reader.Close()
	records, err := pollUntil(ctx, reader, remaining)
	if err != nil {
		return nil, fmt.Errorf("dlq: read %s: %w", topic, err)
	}
	slices.SortFunc(records, func(a, b *kgo.Record) int {
		if a.Partition != b.Partition {
			return int(a.Partition - b.Partition)
		}
		return int(a.Offset - b.Offset)
	})
	if limit > 0 && len(records) > limit {
		records = records[:limit]
	}
	return records, nil
}

// pollUntil reads each partition up to the end offset in remaining.
func pollUntil(ctx context.Context, reader *kgo.Client, remaining map[int32]int64) ([]*kgo.Record, error) {
	var records []*kgo.Record
	for len(remaining) > 0 {
		fetches := reader.PollFetches(ctx)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := fetches.Err0(); err != nil {
			return nil, err
		}
		fetches.EachRecord(func(r *kgo.Record) {
			end, open := remaining[r.Partition]
			if !open || r.Offset >= end {
				return
			}
			records = append(records, r)
			if r.Offset+1 >= end {
				delete(remaining, r.Partition)
			}
		})
	}
	return records, nil
}

func buildEntry(r *kgo.Record) Entry {
	count, _ := strconv.Atoi(readHeader(r, consumer.HeaderReplayCount))
	return Entry{
		Partition:      r.Partition,
		Offset:         r.Offset,
		EventID:        readHeader(r, cloudevent.HeaderID),
		EventType:      readHeader(r, cloudevent.HeaderType),
		TenantID:       readHeader(r, cloudevent.HeaderTenantID),
		OriginTopic:    readHeader(r, consumer.HeaderDeadLetterTopic),
		Reason:         readHeader(r, consumer.HeaderDeadLetterReason),
		Attempts:       readHeader(r, consumer.HeaderDeadLetterAttempts),
		FailedAt:       readHeader(r, consumer.HeaderDeadLetterTime),
		ReplayCount:    count,
		MessageOmitted: isOmitted(r),
	}
}

func isOmitted(r *kgo.Record) bool {
	return readHeader(r, consumer.HeaderDeadLetterOmitted) != ""
}

func buildReplays(records []*kgo.Record, retryTopic string, eventIDs []string) []*kgo.Record {
	var replays []*kgo.Record
	for _, r := range records {
		if isOmitted(r) || (len(eventIDs) > 0 && !slices.Contains(eventIDs, readHeader(r, cloudevent.HeaderID))) {
			continue
		}
		replays = append(replays, buildReplay(r, retryTopic))
	}
	return replays
}

// buildReplay drops the dead letter headers but keeps where the event came from, so a new failure still
// points at the original topic.
func buildReplay(r *kgo.Record, retryTopic string) *kgo.Record {
	count, _ := strconv.Atoi(readHeader(r, consumer.HeaderReplayCount))
	origin := map[string]string{
		consumer.HeaderOriginTopic:     readHeader(r, consumer.HeaderDeadLetterTopic),
		consumer.HeaderOriginPartition: readHeader(r, consumer.HeaderDeadLetterPartition),
		consumer.HeaderOriginOffset:    readHeader(r, consumer.HeaderDeadLetterOffset),
		consumer.HeaderReplayCount:     strconv.Itoa(count + 1),
	}
	headers := make([]kgo.RecordHeader, 0, len(r.Headers))
	for _, h := range r.Headers {
		if _, replaced := origin[h.Key]; replaced || strings.HasPrefix(h.Key, deadLetterPrefix) {
			continue
		}
		headers = append(headers, h)
	}
	for _, key := range []string{consumer.HeaderOriginTopic, consumer.HeaderOriginPartition, consumer.HeaderOriginOffset, consumer.HeaderReplayCount} {
		if origin[key] != "" {
			headers = append(headers, kgo.RecordHeader{Key: key, Value: []byte(origin[key])})
		}
	}
	return &kgo.Record{Topic: retryTopic, Key: r.Key, Value: r.Value, Headers: headers}
}

func readHeader(r *kgo.Record, key string) string {
	for _, h := range r.Headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}
