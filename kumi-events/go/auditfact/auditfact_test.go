package auditfact_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/auditfact"
	"github.com/kumi-blocks/libs/kumi-events/go/catalog"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

var tenant = ids.NewV7()

func buildFact() auditfact.Fact {
	return auditfact.Fact{
		ID:         ids.NewV7(),
		Action:     "user.created",
		TargetType: "user",
		TargetID:   "u-1",
		Result:     auditfact.ResultSuccess,
		Channel:    "api",
		Details:    map[string]any{"role": "admin"},
		Operator:   &auditfact.Operator{ID: "op-1", Role: auditfact.RoleKumiOperator, Reason: "ticket 42", MFA: true},
		OccurredAt: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC),
	}
}

func TestNamesFollowTheProduct(t *testing.T) {
	if got := auditfact.BuildTopic("kagi"); got != "kagi.audit.v1" {
		t.Fatalf("topic = %s", got)
	}
	if got := auditfact.BuildType("kagi"); got != "kagi.audit.recorded.v1" {
		t.Fatalf("type = %s", got)
	}
}

func TestTopicConfigIsAValidDeleteTopic(t *testing.T) {
	topic := auditfact.BuildTopicConfig("kagi")
	c := catalog.Catalog{
		Product: "kagi",
		Version: "1.0.0",
		Topics:  []catalog.Topic{topic},
		Types: []catalog.EventType{{
			Aggregate: auditfact.Aggregate, Fact: auditfact.FactName, Major: auditfact.Major, Topic: topic.Name,
			Class: catalog.ClassAudit, Visibility: catalog.VisibilityInternal, Schema: "AuditFact",
		}},
	}
	if err := c.Validate(time.Now()); err != nil {
		t.Fatal(err)
	}
	if topic.CleanupPolicy != catalog.CleanupDelete || topic.Retention != 7*24*time.Hour || topic.Partitions != 3 {
		t.Fatalf("topic = %+v", topic)
	}
}

func TestBuildMessageFillsTheOutboxRow(t *testing.T) {
	f := buildFact()
	headers := map[string]string{"traceparent": "00-x"}
	m, err := auditfact.BuildMessage("kagi", tenant, f, headers)
	if err != nil {
		t.Fatal(err)
	}
	headers["traceparent"] = "changed"
	switch {
	case m.ID != f.ID, m.TenantID != tenant, m.AggregateID != f.ID.String(), m.AggregateVersion != 1:
		t.Fatalf("identity = %+v", m)
	case m.AggregateType != "audit", m.EventType != "kagi.audit.recorded.v1", m.Topic != "kagi.audit.v1":
		t.Fatalf("names = %+v", m)
	case m.Headers["traceparent"] != "00-x", !m.CreatedAt.Equal(f.OccurredAt):
		t.Fatalf("headers or time = %+v", m)
	}
}

func TestPayloadOmitsEmptyFieldsAndParsesBack(t *testing.T) {
	f := buildFact()
	m, err := auditfact.BuildMessage("kagi", tenant, f, nil)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err = json.Unmarshal(m.Payload, &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "action", "target_type", "target_id", "result", "channel", "details", "operator", "occurred_at"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("payload has no %s", key)
		}
	}
	for _, key := range []string{"error_code", "actor_label", "client_ip", "reason", "version"} {
		if _, ok := raw[key]; ok {
			t.Errorf("payload has empty %s", key)
		}
	}
	parsed, err := auditfact.ParseFact(m.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.ID != f.ID || parsed.Operator == nil || !parsed.Operator.MFA || !parsed.OccurredAt.Equal(f.OccurredAt) {
		t.Fatalf("parsed = %+v", parsed)
	}
	if _, ok := raw["operator"].(map[string]any)["name"]; ok {
		t.Error("operator has an empty name")
	}
}

func TestTheOperatorHeaderReachesTheRecordOnlyForAnOperator(t *testing.T) {
	forged := map[string]string{"kumi_operator": "true", "traceparent": "00-x"}
	byOperator, byCustomer := buildFact(), buildFact()
	byCustomer.Operator = nil
	for name, tc := range map[string]struct {
		fact    auditfact.Fact
		headers map[string]string
		want    bool
	}{
		"operator":                      {byOperator, nil, true},
		"customer":                      {byCustomer, nil, false},
		"customer with a header of its": {byCustomer, forged, false},
	} {
		m, err := auditfact.BuildMessage("kagi", tenant, tc.fact, tc.headers)
		if err != nil {
			t.Fatal(err)
		}
		record, err := cloudevent.BuildRecord("/kagi", m)
		if err != nil {
			t.Fatal(err)
		}
		if got := cloudevent.ReadEnvelope(record); got.ByOperator != tc.want || got.Type != "kagi.audit.recorded.v1" || got.TenantID != tenant || !got.Time.Equal(tc.fact.OccurredAt) {
			t.Errorf("%s: envelope = %+v", name, got)
		}
	}
	if forged["kumi_operator"] != "true" {
		t.Error("BuildMessage changed the headers of the caller")
	}
}

func TestActorLabelIsTrimmedAndCut(t *testing.T) {
	cases := map[string]struct{ label, want string }{
		"name":   {" Ana Souza ", "Ana Souza"},
		"long":   {strings.Repeat("é", auditfact.MaxActorLabelLength+5), strings.Repeat("é", auditfact.MaxActorLabelLength)},
		"absent": {"", ""},
	}
	for name, tc := range cases {
		f := buildFact()
		f.ActorLabel = tc.label
		m, err := auditfact.BuildMessage("kagi", tenant, f, nil)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := auditfact.ParseFact(m.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if parsed.ActorLabel != tc.want {
			t.Errorf("%s: label = %q", name, parsed.ActorLabel)
		}
	}
}

func TestOlderOperatorNameStillParses(t *testing.T) {
	f, err := auditfact.ParseFact([]byte(`{"id":"0193c0de-0000-7000-8000-000000000001","operator":{"id":"op-1","name":"Ana","role":"kumi_operator"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if f.Operator == nil || f.Operator.Name != "Ana" {
		t.Fatalf("operator = %+v", f.Operator)
	}
}

func TestBuildMessageRejectsIncompleteFacts(t *testing.T) {
	cases := map[string]func(*auditfact.Fact, *string, *ids.UUID){
		"product":     func(_ *auditfact.Fact, p *string, _ *ids.UUID) { *p = "Kagi" },
		"tenant":      func(_ *auditfact.Fact, _ *string, tid *ids.UUID) { *tid = ids.Nil },
		"id":          func(f *auditfact.Fact, _ *string, _ *ids.UUID) { f.ID = ids.Nil },
		"action":      func(f *auditfact.Fact, _ *string, _ *ids.UUID) { f.Action = "" },
		"target type": func(f *auditfact.Fact, _ *string, _ *ids.UUID) { f.TargetType = "" },
		"target id":   func(f *auditfact.Fact, _ *string, _ *ids.UUID) { f.TargetID = "" },
		"result":      func(f *auditfact.Fact, _ *string, _ *ids.UUID) { f.Result = "ok" },
		"occurred at": func(f *auditfact.Fact, _ *string, _ *ids.UUID) { f.OccurredAt = time.Time{} },
	}
	for name, mutate := range cases {
		f, product, tid := buildFact(), "kagi", tenant
		mutate(&f, &product, &tid)
		if _, err := auditfact.BuildMessage(product, tid, f, nil); !errors.Is(err, auditfact.ErrInvalidFact) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestParseFactRejectsBrokenJSON(t *testing.T) {
	if _, err := auditfact.ParseFact([]byte(`{"id":"x"}`)); !errors.Is(err, auditfact.ErrInvalidFact) {
		t.Fatalf("err = %v", err)
	}
}
