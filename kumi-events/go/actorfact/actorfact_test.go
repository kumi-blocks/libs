package actorfact_test

import (
	"errors"
	"maps"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.yaml.in/yaml/v3"

	"github.com/kumi-blocks/libs/kumi-events/go/actorfact"
	"github.com/kumi-blocks/libs/kumi-events/go/catalog"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

const product = "kagi"

var at = time.Date(2026, 12, 24, 10, 30, 0, 0, time.UTC)

type actorFields struct {
	ActorID    string `yaml:"actor_id"`
	ActorType  string `yaml:"actor_type"`
	Label      string `yaml:"label"`
	OccurredAt string `yaml:"occurred_at"`
}

type actorSuite struct {
	Tenant string `yaml:"tenant"`
	Topic  struct {
		Name       string            `yaml:"name"`
		Partitions int               `yaml:"partitions"`
		Settings   map[string]string `yaml:"settings"`
	} `yaml:"topic"`
	Build []struct {
		Name        string `yaml:"name"`
		Fact        string `yaml:"fact"`
		actorFields `yaml:",inline"`
		Record      struct {
			Key     string            `yaml:"key"`
			Value   *string           `yaml:"value"`
			Headers map[string]string `yaml:"headers"`
		} `yaml:"record"`
	} `yaml:"build"`
	Parse []struct {
		Name    string       `yaml:"name"`
		Fact    string       `yaml:"fact"`
		Subject string       `yaml:"subject"`
		Data    string       `yaml:"data"`
		Result  *actorFields `yaml:"result"`
	} `yaml:"parse"`
}

func loadSuite(t *testing.T) actorSuite {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "conformance", "actor.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var suite actorSuite
	if err = yaml.Unmarshal(raw, &suite); err != nil {
		t.Fatal(err)
	}
	if len(suite.Build) == 0 || len(suite.Parse) == 0 {
		t.Fatal("the suite has no cases")
	}
	return suite
}

func buildRecord(t *testing.T, tenantID ids.UUID, fact string, f actorFields) *kgo.Record {
	t.Helper()
	occurredAt, err := time.Parse(time.RFC3339Nano, f.OccurredAt)
	if err != nil {
		t.Fatal(err)
	}
	var message outbox.Message
	switch fact {
	case actorfact.FactLabeled:
		message, err = actorfact.BuildLabeled(product, tenantID, actorfact.Labeled{ActorID: f.ActorID, ActorType: f.ActorType, Label: f.Label, OccurredAt: occurredAt}, nil)
	case actorfact.FactForgotten:
		message, err = actorfact.BuildForgotten(product, tenantID, actorfact.Forgotten{ActorID: f.ActorID, OccurredAt: occurredAt}, nil)
	case actorfact.FactRemoved:
		record, buildErr := actorfact.BuildTombstone(product, tenantID, f.ActorID, occurredAt)
		if buildErr != nil {
			t.Fatal(buildErr)
		}
		return record
	default:
		t.Fatalf("unknown fact %q", fact)
	}
	if err != nil {
		t.Fatal(err)
	}
	record, err := cloudevent.BuildRecord(cloudevent.BuildSource(product), message)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestConformanceBuild(t *testing.T) {
	suite := loadSuite(t)
	tenantID, err := ids.Parse(suite.Tenant)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range suite.Build {
		t.Run(c.Name, func(t *testing.T) {
			record := buildRecord(t, tenantID, c.Fact, c.actorFields)
			if record.Topic != suite.Topic.Name || string(record.Key) != c.Record.Key {
				t.Errorf("record = %s %s", record.Topic, record.Key)
			}
			if (record.Value == nil) != (c.Record.Value == nil) || (c.Record.Value != nil && string(record.Value) != *c.Record.Value) {
				t.Errorf("value = %s", record.Value)
			}
			checkHeaders(t, record, c.Record.Headers)
			if _, err := cloudevent.ParseRecord(record); err != nil {
				t.Errorf("the consumer refuses the record: %v", err)
			}
		})
	}
}

func checkHeaders(t *testing.T, record *kgo.Record, want map[string]string) {
	t.Helper()
	headers := map[string]string{}
	for _, h := range record.Headers {
		headers[h.Key] = string(h.Value)
	}
	for key, value := range want {
		if headers[key] != value {
			t.Errorf("%s = %q, want %q", key, headers[key], value)
		}
	}
}

func parseEvent(fact string, event cloudevent.Event) (actorFields, error) {
	if fact == actorfact.FactForgotten {
		f, err := actorfact.ParseForgotten(event)
		return actorFields{ActorID: f.ActorID, OccurredAt: f.OccurredAt.Format(time.RFC3339Nano)}, err
	}
	f, err := actorfact.ParseLabeled(event)
	return actorFields{ActorID: f.ActorID, ActorType: f.ActorType, Label: f.Label, OccurredAt: f.OccurredAt.Format(time.RFC3339Nano)}, err
}

func TestConformanceParse(t *testing.T) {
	for _, c := range loadSuite(t).Parse {
		t.Run(c.Name, func(t *testing.T) {
			got, err := parseEvent(c.Fact, cloudevent.Event{Subject: c.Subject, Data: []byte(c.Data)})
			if c.Result == nil {
				if !errors.Is(err, actorfact.ErrInvalidFact) {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err != nil || got != *c.Result {
				t.Fatalf("fact = %+v %v, want %+v", got, err, *c.Result)
			}
		})
	}
}

func TestTheTopicIsCompactedAndInternal(t *testing.T) {
	want := loadSuite(t).Topic
	topic := actorfact.BuildTopicConfig(product)
	c := catalog.Catalog{Product: product, Version: "1.0.0", Topics: []catalog.Topic{topic}}
	for _, fact := range []string{actorfact.FactLabeled, actorfact.FactForgotten} {
		c.Types = append(c.Types, catalog.EventType{
			Aggregate: actorfact.Aggregate, Fact: fact, Major: actorfact.Major, Topic: topic.Name,
			Class: catalog.ClassAudit, Visibility: catalog.VisibilityInternal, Schema: "Actor",
		})
	}
	if err := c.Validate(time.Now()); err != nil {
		t.Fatal(err)
	}
	if topic.Name != want.Name || topic.Partitions != want.Partitions || !maps.Equal(actorfact.BuildTopicSettings(), want.Settings) {
		t.Fatalf("topic = %+v %v", topic, actorfact.BuildTopicSettings())
	}
}

func TestForgottenComesAfterEveryNameOfTheBatch(t *testing.T) {
	labeled, err := actorfact.BuildLabeled(product, ids.NewV7(), actorfact.Labeled{ActorID: "u-1", ActorType: cloudevent.ActorUser, Label: "Ana", OccurredAt: at.AddDate(100, 0, 0)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	forgotten, err := actorfact.BuildForgotten(product, ids.NewV7(), actorfact.Forgotten{ActorID: "u-1", OccurredAt: at}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if forgotten.AggregateVersion != math.MaxInt64 || labeled.AggregateVersion >= forgotten.AggregateVersion {
		t.Fatalf("versions = %d, %d", labeled.AggregateVersion, forgotten.AggregateVersion)
	}
}

func TestALongLabelIsCut(t *testing.T) {
	long, want := strings.Repeat("é", actorfact.MaxLabelLength+5), strings.Repeat("é", actorfact.MaxLabelLength)
	m, err := actorfact.BuildLabeled(product, ids.NewV7(), actorfact.Labeled{ActorID: "u-1", ActorType: cloudevent.ActorUser, Label: long, OccurredAt: at}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f, err := actorfact.ParseLabeled(cloudevent.Event{Subject: "u-1", Data: m.Payload})
	if err != nil || f.Label != want {
		t.Fatalf("label = %q %v", f.Label, err)
	}
}

// TestARefusalNeverQuotesTheName keeps the name out of the logs of the producer and of the consumer.
func TestARefusalNeverQuotesTheName(t *testing.T) {
	_, err := actorfact.BuildLabeled(product, ids.NewV7(), actorfact.Labeled{ActorID: "u-1", ActorType: "person", Label: "Ana Souza", OccurredAt: at}, nil)
	if err == nil || strings.Contains(err.Error(), "Ana") {
		t.Fatalf("err = %v", err)
	}
	_, err = actorfact.ParseLabeled(cloudevent.Event{Subject: "u-2", Data: []byte(`{"actor_id":"u-1","actor_type":"user","label":"Ana Souza","occurred_at":"2026-12-24T10:30:00Z"}`)})
	if err == nil || strings.Contains(err.Error(), "Ana") {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildRefusesAnIncompleteFact(t *testing.T) {
	valid := actorfact.Labeled{ActorID: "u-1", ActorType: cloudevent.ActorUser, Label: "Ana", OccurredAt: at}
	cases := map[string]struct {
		product string
		tenant  ids.UUID
		change  func(*actorfact.Labeled)
	}{
		"product": {"Kagi", ids.NewV7(), func(*actorfact.Labeled) {}},
		"tenant":  {product, ids.Nil, func(*actorfact.Labeled) {}},
		"actor":   {product, ids.NewV7(), func(f *actorfact.Labeled) { f.ActorID = "" }},
		"time":    {product, ids.NewV7(), func(f *actorfact.Labeled) { f.OccurredAt = time.Time{} }},
	}
	for name, tc := range cases {
		f := valid
		tc.change(&f)
		_, labeledErr := actorfact.BuildLabeled(tc.product, tc.tenant, f, nil)
		_, forgottenErr := actorfact.BuildForgotten(tc.product, tc.tenant, actorfact.Forgotten{ActorID: f.ActorID, OccurredAt: f.OccurredAt}, nil)
		_, tombstoneErr := actorfact.BuildTombstone(tc.product, tc.tenant, f.ActorID, f.OccurredAt)
		for _, err := range []error{labeledErr, forgottenErr, tombstoneErr} {
			if !errors.Is(err, actorfact.ErrInvalidFact) {
				t.Errorf("%s: err = %v", name, err)
			}
		}
	}
}
