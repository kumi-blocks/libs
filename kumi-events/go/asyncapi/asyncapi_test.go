package asyncapi_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-events/go/asyncapi"
	"github.com/kumi-blocks/libs/kumi-events/go/catalog"
)

var today = time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)

func buildCatalog() catalog.Catalog {
	week := 7 * 24 * time.Hour
	return catalog.Catalog{
		Product: "kura",
		Version: "1.0.0",
		Topics: []catalog.Topic{
			{Name: "kura.hold.v1", Partitions: 3, CleanupPolicy: catalog.CleanupDelete, Retention: week},
			{Name: "kura.daily_close.v1", Partitions: 3, CleanupPolicy: catalog.CleanupDelete, Retention: week},
		},
		Types: []catalog.EventType{
			{Aggregate: "hold", Fact: "created", Major: 1, Topic: "kura.hold.v1", Class: catalog.ClassDomain, Visibility: catalog.VisibilityPublic, Schema: "Hold", Summary: "A hold was created.", Deprecated: today},
			{Aggregate: "hold", Fact: "created", Major: 2, Topic: "kura.hold.v1", Class: catalog.ClassDomain, Visibility: catalog.VisibilityPublic, Schema: "HoldV2"},
			{Aggregate: "daily_close", Fact: "balances", Major: 1, Topic: "kura.daily_close.v1", Class: catalog.ClassDomain, Visibility: catalog.VisibilityInternal, Schema: "DailyCloseBalances"},
		},
		Groups: []catalog.Group{{Name: "kura-projector", Topics: []string{"kura.hold.v1", "kagi.access.v1"}}},
	}
}

func readOpenAPI(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func buildDocument(t *testing.T) []byte {
	t.Helper()
	doc, err := asyncapi.Build(buildCatalog(), readOpenAPI(t), today)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestBuiltDocumentMatchesTheCommittedOneAndPassesLint(t *testing.T) {
	doc := buildDocument(t)
	golden := filepath.Join("testdata", "kura-events.v1.yaml")
	if os.Getenv("UPDATE_ASYNCAPI") == "1" {
		if err := os.WriteFile(golden, doc, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := asyncapi.Verify(golden, doc); err != nil {
		t.Fatal(err)
	}
	if err := asyncapi.Lint(doc); err != nil {
		t.Fatal(err)
	}
	again, err := asyncapi.Build(buildCatalog(), readOpenAPI(t), today)
	if err != nil || string(again) != string(doc) {
		t.Fatal("build is not deterministic")
	}
	text := string(doc)
	for _, want := range []string{"asyncapi: 3.0.0", "x-kumi-sunset: \"2027-06-15\"", "x-kumi-max-bytes: 262144", "Money:", "groupId:", "x-kumi-external: true", "retention.ms: 604800000"} {
		if !strings.Contains(text, want) {
			t.Errorf("document has no %q", want)
		}
	}
}

func TestVerifyReportsAnOutdatedDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.yaml")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := asyncapi.Verify(path, buildDocument(t)); err == nil || !strings.Contains(err.Error(), "out of date") {
		t.Fatalf("err = %v", err)
	}
	if err := asyncapi.Verify(filepath.Join(t.TempDir(), "missing.yaml"), nil); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestBuildRejectsMissingAndExternalSchemas(t *testing.T) {
	c := buildCatalog()
	c.Types[2].Schema = "Missing"
	if _, err := asyncapi.Build(c, readOpenAPI(t), today); !errors.Is(err, asyncapi.ErrInvalidDocument) {
		t.Fatalf("missing: err = %v", err)
	}
	c.Types[2].Schema = "External"
	if _, err := asyncapi.Build(c, readOpenAPI(t), today); !errors.Is(err, asyncapi.ErrInvalidDocument) {
		t.Fatalf("external: err = %v", err)
	}
	c.Types[2].Schema = ""
	if _, err := asyncapi.Build(c, readOpenAPI(t), today); !errors.Is(err, catalog.ErrInvalidCatalog) {
		t.Fatalf("invalid catalog: err = %v", err)
	}
	if _, err := asyncapi.Build(buildCatalog(), []byte(":"), today); err == nil {
		t.Fatal("broken openapi accepted")
	}
}

func TestLintFindsBrokenRules(t *testing.T) {
	doc := string(buildDocument(t))
	cases := map[string][2]string{
		"version":       {"asyncapi: 3.0.0", "asyncapi: 2.6.0"},
		"class":         {"x-kumi-class: domain", "x-kumi-class: other"},
		"public size":   {"x-kumi-max-bytes: 262144", "x-kumi-max-bytes: 999999"},
		"sunset":        {`x-kumi-sunset: "2027-06-15"`, `x-kumi-sunset: "2028-01-01"`},
		"source":        {"const: /kura", "const: /kagi"},
		"partitions":    {"partitions: 3", "partitions: 0"},
		"dataschema":    {"x-kumi-dataschema: urn:kumi:schema:kura:kura.daily_close.balances.v1", "x-kumi-dataschema: x"},
		"external ref":  {"$ref: '#/components/schemas/Money'", "$ref: 'https://example.com/money.json'"},
		"no successor":  {"x-kumi-deprecated: \"2026-12-17\"", "x-kumi-deprecated: \"2026-12-17\"\n      extra: 1"},
		"not a message": {"name: kura.hold.created.v2", "name: kura.hold.created.v2\n    x-kumi-visibility: open"},
	}
	for name, change := range cases {
		if !strings.Contains(doc, change[0]) {
			t.Fatalf("%s: fixture has no %q", name, change[0])
		}
		broken := strings.Replace(doc, change[0], change[1], 1)
		if name == "no successor" {
			broken = strings.ReplaceAll(doc, "kura.hold.created.v2:", "kura.hold.updated.v2:")
		}
		if err := asyncapi.Lint([]byte(broken)); !errors.Is(err, asyncapi.ErrInvalidDocument) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if err := asyncapi.Lint([]byte("")); err == nil {
		t.Fatal("empty document accepted")
	}
}

func buildWithOpenAPI(t *testing.T, c catalog.Catalog, mutate func(string) string) []byte {
	t.Helper()
	doc, err := asyncapi.Build(c, []byte(mutate(string(readOpenAPI(t)))), today)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func listReasons(changes []asyncapi.Change) []string {
	reasons := make([]string, len(changes))
	for i, c := range changes {
		reasons[i] = c.String()
	}
	return reasons
}

func TestDiffAcceptsCompatibleChanges(t *testing.T) {
	base := buildDocument(t)
	head := buildWithOpenAPI(t, buildCatalog(), func(s string) string {
		return strings.Replace(s, "        tags:\n", "        note:\n          type: string\n        tags:\n", 1)
	})
	changes, err := asyncapi.Diff(base, head, today)
	if err != nil || len(changes) != 0 {
		t.Fatalf("changes = %v, err = %v", listReasons(changes), err)
	}
}

func TestDiffFindsBreakingChanges(t *testing.T) {
	base := buildDocument(t)
	cases := map[string]struct {
		mutate func(string) string
		want   string
	}{
		"new required field": {func(s string) string {
			return strings.Replace(s, "required: [id, version, amount, status]", "required: [id, version, amount, status, tags]", 1)
		}, "payload.tags: field became required"},
		"required removed": {func(s string) string {
			return strings.Replace(s, "required: [id, version, amount, status]", "required: [id, version, amount]", 1)
		}, "payload.status: required field removed"},
		"type changed": {func(s string) string {
			return strings.Replace(s, "        version:\n          type: integer\n          format: int64", "        version:\n          type: string\n          format: int64", 1)
		}, "payload.version: type changed"},
		"nested type changed": {func(s string) string {
			return strings.Replace(s, "        value:\n          type: string", "        value:\n          type: number", 1)
		}, "payload.amount.value: type changed"},
		"enum value removed": {func(s string) string {
			return strings.Replace(s, "enum: [active, committed, canceled]", "enum: [active, committed]", 1)
		}, "enum value canceled removed"},
		"enum value added": {func(s string) string {
			return strings.Replace(s, "enum: [active, committed, canceled]", "enum: [active, committed, canceled, expired]", 1)
		}, "enum value expired added to a closed enum"},
		"format changed": {func(s string) string {
			return strings.Replace(s, "        id:\n          type: string\n          format: uuid", "        id:\n          type: string\n          format: uri", 1)
		}, "format changed"},
		"items changed": {func(s string) string {
			return strings.Replace(s, "          items:\n            type: string", "          items:\n            type: integer", 1)
		}, "payload.tags[]: type changed"},
	}
	for name, tc := range cases {
		head := buildWithOpenAPI(t, buildCatalog(), tc.mutate)
		changes, err := asyncapi.Diff(base, head, today)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(listReasons(changes), func(r string) bool { return strings.Contains(r, tc.want) }) {
			t.Errorf("%s: changes = %v", name, listReasons(changes))
		}
	}
}

func TestDiffAllowsAnOpenEnumToGrow(t *testing.T) {
	open := func(s string) string {
		return strings.Replace(s, "enum: [active, committed, canceled]", "x-kumi-open-enum: true\n          enum: [active, committed, canceled]", 1)
	}
	base := buildWithOpenAPI(t, buildCatalog(), open)
	head := buildWithOpenAPI(t, buildCatalog(), func(s string) string {
		return strings.Replace(open(s), "enum: [active, committed, canceled]", "enum: [active, committed, canceled, expired]", 1)
	})
	if changes, _ := asyncapi.Diff(base, head, today); len(changes) != 0 {
		t.Fatalf("changes = %v", listReasons(changes))
	}
}

func TestDiffAllowsRemovingATypeOnlyAfterItsWindow(t *testing.T) {
	base := buildDocument(t)
	c := buildCatalog()
	c.Types = c.Types[1:]
	head, err := asyncapi.Build(c, readOpenAPI(t), today)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := asyncapi.Diff(base, head, today)
	if err != nil || len(changes) != 1 || !strings.Contains(changes[0].String(), "removed before the end") {
		t.Fatalf("changes = %v, err = %v", listReasons(changes), err)
	}
	if changes, _ := asyncapi.Diff(base, head, today.Add(catalog.CoexistenceWindow)); len(changes) != 0 {
		t.Fatalf("after the window: %v", listReasons(changes))
	}
}

func TestDiffFindsATopicChange(t *testing.T) {
	base := buildDocument(t)
	c := buildCatalog()
	c.Topics = append(c.Topics, catalog.Topic{Name: "kura.hold.v2", Partitions: 3, CleanupPolicy: catalog.CleanupCompact})
	c.Types[1].Topic = "kura.hold.v2"
	c.Types[0].Deprecated = time.Time{}
	head, err := asyncapi.Build(c, readOpenAPI(t), today)
	if err != nil {
		t.Fatal(err)
	}
	changes, _ := asyncapi.Diff(base, head, today)
	if !slices.ContainsFunc(listReasons(changes), func(r string) bool { return strings.Contains(r, "topic changed") }) {
		t.Fatalf("changes = %v", listReasons(changes))
	}
	if _, err := asyncapi.Diff([]byte(":"), head, today); err == nil {
		t.Fatal("broken base accepted")
	}
}

func TestListTopicsAddsTheGroupTopics(t *testing.T) {
	doc := buildDocument(t)
	topics, err := asyncapi.ListTopics(doc, doc)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(topics))
	for _, topic := range topics {
		names = append(names, topic.Name)
	}
	want := []string{"kura-projector.dlq", "kura-projector.retry", "kura.daily_close.v1", "kura.hold.v1"}
	if !slices.Equal(names, want) {
		t.Fatalf("topics = %v", names)
	}
	if topics[0].Config["retention.ms"] != "1209600000" || topics[3].Config["cleanup.policy"] != "delete" || topics[3].Partitions != 3 {
		t.Fatalf("topics = %+v", topics)
	}
	other := strings.Replace(string(doc), "partitions: 3", "partitions: 12", 1)
	if _, err := asyncapi.ListTopics(doc, []byte(other)); !errors.Is(err, asyncapi.ErrInvalidDocument) {
		t.Fatalf("conflict: err = %v", err)
	}
}

func TestListPublicTypesHasSelfContainedSchemas(t *testing.T) {
	types, err := asyncapi.ListPublicTypes(buildDocument(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(types) != 2 || types[0].Type != "kura.hold.created.v1" || types[0].Sunset != "2027-06-15" || types[0].Topic != "kura.hold.v1" || types[0].Source != "/kura" {
		t.Fatalf("types = %+v", types)
	}
	raw, err := json.Marshal(types[0].Schema)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "#/components/") || !strings.Contains(text, `"#/$defs/Money"`) || !strings.Contains(text, `"#/$defs/Hold"`) {
		t.Fatalf("schema = %s", text)
	}
}

func TestAuditClassBuildsAndLintsButNeverPublic(t *testing.T) {
	c := buildCatalog()
	c.Types[2].Class = catalog.ClassAudit
	doc, err := asyncapi.Build(c, readOpenAPI(t), today)
	if err != nil {
		t.Fatal(err)
	}
	if err := asyncapi.Lint(doc); err != nil {
		t.Fatal(err)
	}
	text := string(doc)
	if !strings.Contains(text, "x-kumi-class: audit") || !strings.Contains(text, "x-kumi-visibility: internal") {
		t.Fatal("document has no internal audit message")
	}
	public := strings.Replace(text, "x-kumi-visibility: internal", "x-kumi-visibility: public", 1)
	if err := asyncapi.Lint([]byte(public)); !errors.Is(err, asyncapi.ErrInvalidDocument) {
		t.Fatalf("public audit: err = %v", err)
	}
}
