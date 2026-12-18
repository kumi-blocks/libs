package catalog_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-events/go/catalog"
)

var today = time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)

func buildCatalog() catalog.Catalog {
	return catalog.Catalog{
		Product: "kura",
		Version: "1.0.0",
		Topics: []catalog.Topic{
			{Name: "kura.hold.v1", Partitions: 3, CleanupPolicy: catalog.CleanupDelete, Retention: 7 * 24 * time.Hour},
		},
		Types: []catalog.EventType{
			{Aggregate: "hold", Fact: "created", Major: 1, Topic: "kura.hold.v1", Class: catalog.ClassDomain, Visibility: catalog.VisibilityPublic, Schema: "Hold", Deprecated: today.Add(-10 * 24 * time.Hour)},
			{Aggregate: "hold", Fact: "created", Major: 2, Topic: "kura.hold.v1", Class: catalog.ClassDomain, Visibility: catalog.VisibilityPublic, Schema: "HoldV2"},
		},
		Groups: []catalog.Group{{Name: "kura-projector", Topics: []string{"kura.hold.v1"}}},
	}
}

func TestValidCatalogPasses(t *testing.T) {
	if err := buildCatalog().Validate(today); err != nil {
		t.Fatal(err)
	}
}

func TestValidateReportsEveryRule(t *testing.T) {
	cases := map[string]func(*catalog.Catalog){
		"product":            func(c *catalog.Catalog) { c.Product = "Kura" },
		"version":            func(c *catalog.Catalog) { c.Version = "" },
		"topic of another":   func(c *catalog.Catalog) { c.Topics[0].Name = "kagi.hold.v1" },
		"partitions":         func(c *catalog.Catalog) { c.Topics[0].Partitions = 0 },
		"cleanup":            func(c *catalog.Catalog) { c.Topics[0].CleanupPolicy = "archive" },
		"retention":          func(c *catalog.Catalog) { c.Topics[0].Retention = 0 },
		"duplicate type":     func(c *catalog.Catalog) { c.Types = append(c.Types, c.Types[1]) },
		"undeclared topic":   func(c *catalog.Catalog) { c.Types[1].Topic = "kura.other.v1" },
		"aggregate of topic": func(c *catalog.Catalog) { c.Types[1].Aggregate = "account" },
		"class":              func(c *catalog.Catalog) { c.Types[1].Class = "event" },
		"visibility":         func(c *catalog.Catalog) { c.Types[1].Visibility = "open" },
		"public control":     func(c *catalog.Catalog) { c.Types[1].Class = catalog.ClassControl },
		"public audit":       func(c *catalog.Catalog) { c.Types[1].Class = catalog.ClassAudit },
		"schema":             func(c *catalog.Catalog) { c.Types[1].Schema = "" },
		"no successor":       func(c *catalog.Catalog) { c.Types = c.Types[:1] },
		"window ended":       func(c *catalog.Catalog) { c.Types[0].Deprecated = today.Add(-catalog.CoexistenceWindow) },
		"group":              func(c *catalog.Catalog) { c.Groups[0].Topics = nil },
		"group topic":        func(c *catalog.Catalog) { c.Groups[0].Topics = []string{"holds"} },
		"type name":          func(c *catalog.Catalog) { c.Types[1].Fact = "Created" },
	}
	for name, mutate := range cases {
		c := buildCatalog()
		c.Topics = append([]catalog.Topic(nil), c.Topics...)
		c.Types = append([]catalog.EventType(nil), c.Types...)
		c.Groups = append([]catalog.Group(nil), c.Groups...)
		mutate(&c)
		if err := c.Validate(today); !errors.Is(err, catalog.ErrInvalidCatalog) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestInternalAuditClassIsValid(t *testing.T) {
	c := buildCatalog()
	c.Types = append([]catalog.EventType(nil), c.Types...)
	c.Types[1].Class = catalog.ClassAudit
	c.Types[1].Visibility = catalog.VisibilityInternal
	c.Types[0].Class = catalog.ClassAudit
	c.Types[0].Visibility = catalog.VisibilityInternal
	if err := c.Validate(today); err != nil {
		t.Fatal(err)
	}
}

func TestBuildMessagesPublishesEveryMajorInsideTheWindow(t *testing.T) {
	c := buildCatalog()
	fact := catalog.Fact{
		Aggregate: "hold", Fact: "created", AggregateID: "h-1", AggregateVersion: 4,
		Headers:  map[string]string{"traceparent": "00-x"},
		Payloads: map[int]any{1: map[string]string{"id": "h-1"}, 2: json.RawMessage(`{"id":"h-1","v":2}`)},
	}

	messages, err := c.BuildMessages(today, fact)
	if err != nil {
		t.Fatal(err)
	}

	if len(messages) != 2 || messages[0].ID == messages[1].ID {
		t.Fatalf("messages = %+v", messages)
	}
	if messages[0].EventType != "kura.hold.created.v1" || string(messages[0].Payload) != `{"id":"h-1"}` || messages[0].Topic != "kura.hold.v1" {
		t.Fatalf("v1 = %+v", messages[0])
	}
	if messages[1].EventType != "kura.hold.created.v2" || string(messages[1].Payload) != `{"id":"h-1","v":2}` || messages[1].AggregateVersion != 4 || messages[1].Headers["traceparent"] != "00-x" {
		t.Fatalf("v2 = %+v", messages[1])
	}

	afterWindow := today.Add(catalog.CoexistenceWindow)
	if _, endedErr := c.BuildMessages(afterWindow, fact); endedErr == nil || !strings.Contains(endedErr.Error(), "not published") {
		t.Fatalf("payload for an ended major: err = %v", endedErr)
	}
	delete(fact.Payloads, 1)
	messages, err = c.BuildMessages(afterWindow, fact)
	if err != nil || len(messages) != 1 {
		t.Fatalf("after window: %v %v", messages, err)
	}
}

func TestBuildMessagesNeedsEveryActivePayloadAndAKnownFact(t *testing.T) {
	c := buildCatalog()
	if _, err := c.BuildMessages(today, catalog.Fact{Aggregate: "hold", Fact: "created", Payloads: map[int]any{2: 1}}); !errors.Is(err, catalog.ErrInvalidCatalog) {
		t.Fatalf("missing v1: err = %v", err)
	}
	if _, err := c.BuildMessages(today, catalog.Fact{Aggregate: "hold", Fact: "expired", Payloads: map[int]any{1: 1}}); !errors.Is(err, catalog.ErrInvalidCatalog) {
		t.Fatalf("unknown fact: err = %v", err)
	}
	if _, err := c.BuildMessages(today, catalog.Fact{Aggregate: "hold", Fact: "created", Payloads: map[int]any{1: 1, 2: func() {}}}); err == nil {
		t.Fatal("unencodable payload accepted")
	}
}

func TestTypeHelpers(t *testing.T) {
	c := buildCatalog()
	if c.Source() != "/kura" {
		t.Fatalf("source = %s", c.Source())
	}
	v1, ok := c.FindType("kura.hold.created.v1")
	if !ok || v1.SunsetAt() != v1.Deprecated.Add(catalog.CoexistenceWindow) {
		t.Fatalf("v1 = %+v", v1)
	}
	if _, ok := c.FindType("kura.hold.created.v3"); ok {
		t.Fatal("found an undeclared type")
	}
	if v2, _ := c.FindType("kura.hold.created.v2"); !v2.SunsetAt().IsZero() {
		t.Fatal("active type has a sunset")
	}
}
