package erasure

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

func buildReport() Report {
	return Report{ErasureID: ids.NewV7(), TenantID: ids.NewV7(), Mode: tenancy.ErasureErase, Result: Done, OccurredAt: time.Now().UTC(),
		Classes: []ClassReport{{Name: "subscriptions", Found: 12, Deleted: 12}, {Name: "ledger", Found: 7, Remaining: 7, Retained: "legal_hold"}}}
}

func TestTheTypeBelongsToTheProduct(t *testing.T) {
	if err := cloudevent.ValidateNames("/nagare", BuildType("nagare")); err != nil {
		t.Fatal(err)
	}
	if got := BuildTopicConfig("nagare").Name; got != "nagare.erasure.v1" {
		t.Fatalf("topic = %s", got)
	}
}

func TestParseReportRefusesWhatKanriCannotTrust(t *testing.T) {
	for name, change := range map[string]func(*Report){
		"no erasure":             func(r *Report) { r.ErasureID = ids.Nil },
		"no tenant":              func(r *Report) { r.TenantID = ids.Nil },
		"unknown mode":           func(r *Report) { r.Mode = "shred" },
		"unknown result":         func(r *Report) { r.Result = "maybe" },
		"done with a blocker":    func(r *Report) { r.Blockers = []Blocker{{Class: "outbox", Reason: "unpublished_events"}} },
		"blocked without reason": func(r *Report) { r.Result = Blocked },
		"no time":                func(r *Report) { r.OccurredAt = time.Time{} },
		"negative count":         func(r *Report) { r.Classes[0].Remaining = -1 },
		"class without a name":   func(r *Report) { r.Classes[0].Name = "" },
	} {
		report := buildReport()
		change(&report)
		raw, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseReport(raw); !errors.Is(err, ErrInvalidReport) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	raw, err := json.Marshal(buildReport())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseReport(raw); err != nil {
		t.Error(err)
	}
}
