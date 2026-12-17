package cloudevent

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/twmb/franz-go/pkg/kgo"
)

const attributePrefix = "ce_"

var producerAttributes = map[string]bool{HeaderActorID: true, HeaderActorType: true}

func BuildPartitionKey(tenantID ids.UUID, aggregateID string) string {
	return tenantID.String() + ":" + aggregateID
}

func BuildRecord(source string, m outbox.Message) (*kgo.Record, error) {
	if err := validateMessage(source, m); err != nil {
		return nil, err
	}
	headers := map[string]string{HeaderContentType: DefaultContentType}
	for key, value := range m.Headers {
		if !strings.HasPrefix(key, attributePrefix) || producerAttributes[key] {
			headers[key] = value
		}
	}
	if err := (Actor{ID: headers[HeaderActorID], Type: headers[HeaderActorType]}).validate(); err != nil {
		return nil, err
	}
	headers[HeaderSpecVersion] = SpecVersion
	headers[HeaderID] = m.ID.String()
	headers[HeaderSource] = source
	headers[HeaderType] = m.EventType
	headers[HeaderTime] = m.CreatedAt.UTC().Format(time.RFC3339Nano)
	headers[HeaderSubject] = m.AggregateID
	headers[HeaderDataSchema] = BuildDataSchema(m.EventType)
	headers[HeaderTenantID] = m.TenantID.String()
	headers[HeaderAggregateType] = m.AggregateType
	headers[HeaderAggregateVersion] = strconv.FormatInt(m.AggregateVersion, 10)

	record := &kgo.Record{
		Topic: m.Topic,
		Key:   []byte(BuildPartitionKey(m.TenantID, m.AggregateID)),
		Value: m.Payload,
	}
	for _, key := range slices.Sorted(maps.Keys(headers)) {
		record.Headers = append(record.Headers, kgo.RecordHeader{Key: key, Value: []byte(headers[key])})
	}
	return record, nil
}

func validateMessage(source string, m outbox.Message) error {
	switch {
	case source == "":
		return fmt.Errorf("%w: empty source", ErrInvalidEvent)
	case m.ID.IsNil():
		return fmt.Errorf("%w: empty id", ErrInvalidEvent)
	case m.TenantID.IsNil():
		return fmt.Errorf("%w: empty tenant id", ErrInvalidEvent)
	case m.AggregateID == "":
		return fmt.Errorf("%w: empty aggregate id", ErrInvalidEvent)
	case m.EventType == "":
		return fmt.Errorf("%w: empty event type", ErrInvalidEvent)
	case m.Topic == "":
		return fmt.Errorf("%w: empty topic", ErrInvalidEvent)
	}
	return nil
}

func ParseRecord(record *kgo.Record) (Event, error) {
	headers := map[string]string{}
	for _, h := range record.Headers {
		headers[h.Key] = string(h.Value)
	}
	if headers[HeaderSpecVersion] != SpecVersion {
		return Event{}, fmt.Errorf("%w: unsupported %s %q", ErrInvalidEvent, HeaderSpecVersion, headers[HeaderSpecVersion])
	}
	for _, required := range []string{HeaderSource, HeaderType} {
		if headers[required] == "" {
			return Event{}, fmt.Errorf("%w: missing %s", ErrInvalidEvent, required)
		}
	}
	event := Event{
		Source:          headers[HeaderSource],
		Type:            headers[HeaderType],
		Subject:         headers[HeaderSubject],
		DataSchema:      headers[HeaderDataSchema],
		AggregateType:   headers[HeaderAggregateType],
		Actor:           Actor{ID: headers[HeaderActorID], Type: headers[HeaderActorType]},
		DataContentType: headers[HeaderContentType],
		Data:            record.Value,
	}
	var err error
	if event.ID, err = parseUUIDHeader(headers, HeaderID); err != nil {
		return Event{}, err
	}
	if event.TenantID, err = parseUUIDHeader(headers, HeaderTenantID); err != nil {
		return Event{}, err
	}
	if raw := headers[HeaderTime]; raw != "" {
		if event.Time, err = time.Parse(time.RFC3339Nano, raw); err != nil {
			return Event{}, fmt.Errorf("%w: %s: %w", ErrInvalidEvent, HeaderTime, err)
		}
	}
	if raw := headers[HeaderAggregateVersion]; raw != "" {
		if event.AggregateVersion, err = strconv.ParseInt(raw, 10, 64); err != nil {
			return Event{}, fmt.Errorf("%w: %s: %w", ErrInvalidEvent, HeaderAggregateVersion, err)
		}
	}
	return event, nil
}

func parseUUIDHeader(headers map[string]string, key string) (ids.UUID, error) {
	id, err := ids.Parse(headers[key])
	if err != nil || id.IsNil() {
		return ids.Nil, fmt.Errorf("%w: invalid %s %q", ErrInvalidEvent, key, headers[key])
	}
	return id, nil
}
