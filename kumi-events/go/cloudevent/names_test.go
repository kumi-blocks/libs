package cloudevent_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

func TestParseTypeSplitsTheName(t *testing.T) {
	name, err := cloudevent.ParseType("kura.scheduled_transaction.posted.v2")
	if err != nil {
		t.Fatal(err)
	}
	want := cloudevent.TypeName{Product: "kura", Aggregate: "scheduled_transaction", Fact: "posted", Major: 2}
	if name != want || name.String() != "kura.scheduled_transaction.posted.v2" || name.Family() != "kura.scheduled_transaction.posted" {
		t.Fatalf("name = %+v", name)
	}
}

func TestParseTypeRejectsNamesOutsideTheRule(t *testing.T) {
	for _, eventType := range []string{"", "kura.account.created", "kura.account.created.v0", "kura.account.v1", "Kura.account.created.v1", "kura.account.created.v1.extra", "kagi.access.revoked"} {
		if _, err := cloudevent.ParseType(eventType); !errors.Is(err, cloudevent.ErrInvalidEvent) {
			t.Errorf("%q: err = %v", eventType, err)
		}
	}
}

func TestIsSameFamilyIgnoresOnlyTheMajor(t *testing.T) {
	for other, want := range map[string]bool{
		"kagi.access.revoked.v1": true,
		"kagi.access.revoked.v3": true,
		"kagi.access.revoked":    false,
		"kagi.access.granted.v1": false,
		"kura.access.revoked.v1": false,
	} {
		if got := cloudevent.IsSameFamily(other, "kagi.access.revoked.v1"); got != want {
			t.Errorf("%q = %v", other, got)
		}
	}
	if cloudevent.IsSameFamily("kagi.access.revoked.v1", "kagi.access.revoked") {
		t.Error("a family is only taken from a valid type")
	}
}

func TestDataSchemaIsAnURNOfTheProduct(t *testing.T) {
	if got := cloudevent.BuildDataSchema("kura.hold.created.v1"); got != "urn:kumi:schema:kura:kura.hold.created.v1" {
		t.Fatalf("dataschema = %q", got)
	}
}

func TestExtensionNamesFollowCloudEvents(t *testing.T) {
	for _, name := range []string{"tenantid", "aggregatetype", "aggregateversion", "actorid", "actortype", "dataschema"} {
		if !cloudevent.IsValidExtensionName(name) {
			t.Errorf("%q should be valid", name)
		}
	}
	for _, name := range []string{"tenant_id", "TenantID", "", "a-b"} {
		if cloudevent.IsValidExtensionName(name) {
			t.Errorf("%q should be invalid", name)
		}
	}
}

func TestBuildHeadersCarriesTheActor(t *testing.T) {
	headers, err := cloudevent.BuildHeaders(context.Background(), cloudevent.Actor{ID: "client-1", Type: cloudevent.ActorApp})
	if err != nil {
		t.Fatal(err)
	}
	if headers[cloudevent.HeaderActorID] != "client-1" || headers[cloudevent.HeaderActorType] != "app" {
		t.Fatalf("headers = %v", headers)
	}
	if _, invalidErr := cloudevent.BuildHeaders(context.Background(), cloudevent.Actor{ID: "x", Type: "robot"}); !errors.Is(invalidErr, cloudevent.ErrInvalidEvent) {
		t.Fatalf("err = %v", invalidErr)
	}
	empty, err := cloudevent.BuildHeaders(context.Background(), cloudevent.Actor{})
	if err != nil || len(empty) != 0 {
		t.Fatalf("headers = %v, err = %v", empty, err)
	}
}

func TestMarshalStructuredKeepsOnlyPublicAttributes(t *testing.T) {
	event := cloudevent.Event{
		ID: ids.NewV7(), Source: "/kura", Type: "kura.hold.created.v1", Subject: "h-1",
		Time: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC), TenantID: ids.NewV7(),
		AggregateType: "hold", AggregateVersion: 3, Actor: cloudevent.Actor{ID: "u", Type: "user"},
		DataContentType: "application/json", Data: []byte(`{"id":"h-1"}`),
	}
	body, err := cloudevent.MarshalStructured(event)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"tenantid", "aggregatetype", "aggregateversion", "actorid", "actortype"} {
		if _, ok := got[key]; ok {
			t.Errorf("%s must not be public", key)
		}
	}
	if got["dataschema"] != "urn:kumi:schema:kura:kura.hold.created.v1" || got["time"] != "2026-12-17T10:00:00Z" || got["specversion"] != "1.0" {
		t.Fatalf("body = %s", body)
	}
	if data, _ := got["data"].(map[string]any); data["id"] != "h-1" {
		t.Fatalf("data = %v", got["data"])
	}
}

func TestMarshalStructuredEncodesBinaryData(t *testing.T) {
	event := cloudevent.Event{ID: ids.NewV7(), Source: "/kura", Type: "kura.hold.created.v1", DataContentType: "application/protobuf", Data: []byte{1, 2}}
	body, err := cloudevent.MarshalStructured(event)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got["data_base64"] != "AQI=" {
		t.Fatalf("body = %s", body)
	}
	event.DataContentType, event.Data = "application/json", []byte("{")
	if _, err := cloudevent.MarshalStructured(event); !errors.Is(err, cloudevent.ErrInvalidEvent) {
		t.Fatalf("err = %v", err)
	}
}

func TestValidateNamesTiesTheTypeToTheSourceProduct(t *testing.T) {
	if err := cloudevent.ValidateNames("/kura", "kura.account.created.v1"); err != nil {
		t.Fatal(err)
	}
	cases := map[string][2]string{
		"source without leading slash": {"kura", "kura.account.created.v1"},
		"source with a path":           {"/kumi/kura", "kura.account.created.v1"},
		"type without major":           {"/kura", "kura.account.created"},
		"type of another product":      {"/kura", "kagi.access.revoked.v1"},
	}
	for name, c := range cases {
		if err := cloudevent.ValidateNames(c[0], c[1]); !errors.Is(err, cloudevent.ErrInvalidEvent) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
