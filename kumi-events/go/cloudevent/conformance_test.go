package cloudevent_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.yaml.in/yaml/v3"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

type conformanceMessage struct {
	ID               string            `yaml:"id"`
	TenantID         string            `yaml:"tenant_id"`
	AggregateType    string            `yaml:"aggregate_type"`
	AggregateID      string            `yaml:"aggregate_id"`
	AggregateVersion int64             `yaml:"aggregate_version"`
	EventType        string            `yaml:"event_type"`
	Topic            string            `yaml:"topic"`
	CreatedAt        string            `yaml:"created_at"`
	Payload          string            `yaml:"payload"`
	Headers          map[string]string `yaml:"headers"`
}

type conformanceRecord struct {
	Topic   string      `yaml:"topic"`
	Key     string      `yaml:"key"`
	Value   string      `yaml:"value"`
	Headers [][2]string `yaml:"headers"`
}

type conformanceEvent struct {
	ID               string `yaml:"id"`
	Source           string `yaml:"source"`
	Type             string `yaml:"type"`
	Subject          string `yaml:"subject"`
	Time             string `yaml:"time"`
	TenantID         string `yaml:"tenant_id"`
	AggregateType    string `yaml:"aggregate_type"`
	AggregateVersion int64  `yaml:"aggregate_version"`
	DataContentType  string `yaml:"data_content_type"`
	DataSchema       string `yaml:"data_schema"`
	ActorID          string `yaml:"actor_id"`
	ActorType        string `yaml:"actor_type"`
}

type recordSuite struct {
	Build []struct {
		Name    string             `yaml:"name"`
		Source  string             `yaml:"source"`
		Message conformanceMessage `yaml:"message"`
		Record  conformanceRecord  `yaml:"record"`
	} `yaml:"build"`
	Invalid []struct {
		Name    string             `yaml:"name"`
		Source  string             `yaml:"source"`
		Message conformanceMessage `yaml:"message"`
	} `yaml:"invalid"`
	Parse []struct {
		Name    string            `yaml:"name"`
		Headers map[string]string `yaml:"headers"`
		Event   *conformanceEvent `yaml:"event"`
	} `yaml:"parse"`
}

func loadRecordSuite(t *testing.T) recordSuite {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "conformance", "record.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var suite recordSuite
	if err := yaml.Unmarshal(raw, &suite); err != nil {
		t.Fatal(err)
	}
	return suite
}

func toMessage(t *testing.T, m conformanceMessage) outbox.Message {
	t.Helper()
	createdAt, err := time.Parse(time.RFC3339Nano, m.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	return outbox.Message{
		ID:               mustParseID(t, m.ID),
		TenantID:         mustParseID(t, m.TenantID),
		AggregateType:    m.AggregateType,
		AggregateID:      m.AggregateID,
		AggregateVersion: m.AggregateVersion,
		EventType:        m.EventType,
		Topic:            m.Topic,
		Headers:          m.Headers,
		Payload:          []byte(m.Payload),
		CreatedAt:        createdAt,
	}
}

func mustParseID(t *testing.T, raw string) ids.UUID {
	t.Helper()
	id, err := ids.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestConformanceBuildRecord(t *testing.T) {
	for _, c := range loadRecordSuite(t).Build {
		t.Run(c.Name, func(t *testing.T) {
			record, err := cloudevent.BuildRecord(c.Source, toMessage(t, c.Message))
			if err != nil {
				t.Fatal(err)
			}
			if record.Topic != c.Record.Topic || string(record.Key) != c.Record.Key || string(record.Value) != c.Record.Value {
				t.Fatalf("record = %s %s %s", record.Topic, record.Key, record.Value)
			}
			if len(record.Headers) != len(c.Record.Headers) {
				t.Fatalf("headers = %v", record.Headers)
			}
			for i, want := range c.Record.Headers {
				if got := record.Headers[i]; got.Key != want[0] || string(got.Value) != want[1] {
					t.Errorf("header %d = %s=%s, want %s=%s", i, got.Key, got.Value, want[0], want[1])
				}
			}
		})
	}
}

func TestConformanceInvalidMessages(t *testing.T) {
	for _, c := range loadRecordSuite(t).Invalid {
		t.Run(c.Name, func(t *testing.T) {
			if _, err := cloudevent.BuildRecord(c.Source, toMessage(t, c.Message)); !errors.Is(err, cloudevent.ErrInvalidEvent) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestConformanceParseRecord(t *testing.T) {
	for _, c := range loadRecordSuite(t).Parse {
		t.Run(c.Name, func(t *testing.T) {
			record := &kgo.Record{Value: []byte("data")}
			for key, value := range c.Headers {
				record.Headers = append(record.Headers, kgo.RecordHeader{Key: key, Value: []byte(value)})
			}
			event, err := cloudevent.ParseRecord(record)
			if c.Event == nil {
				if !errors.Is(err, cloudevent.ErrInvalidEvent) {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := toConformanceEvent(event)
			if got != *c.Event || string(event.Data) != "data" {
				t.Fatalf("event = %+v, want %+v", got, *c.Event)
			}
		})
	}
}

func toConformanceEvent(event cloudevent.Event) conformanceEvent {
	got := conformanceEvent{
		ID: event.ID.String(), Source: event.Source, Type: event.Type, Subject: event.Subject,
		TenantID: event.TenantID.String(), AggregateType: event.AggregateType,
		AggregateVersion: event.AggregateVersion, DataContentType: event.DataContentType,
		DataSchema: event.DataSchema, ActorID: event.Actor.ID, ActorType: event.Actor.Type,
	}
	if !event.Time.IsZero() {
		got.Time = event.Time.UTC().Format(time.RFC3339Nano)
	}
	return got
}
