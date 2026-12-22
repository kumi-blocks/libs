package registry

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const encodedFile = `[
  {
    "tenant_id": "01900000-0000-7000-8000-00000000000a",
    "version": 7,
    "status": "active",
    "status_reason": null,
    "products": {
      "kura": {
        "rate": null,
        "resource_limits": {},
        "usage_blocked": false
      }
    },
    "extensions": {
      "kiroku": {
        "rate": null,
        "resource_limits": {},
        "always_on": true
      },
      "nagare": {
        "rate": {
          "rps": 5,
          "burst": 10
        },
        "resource_limits": {
          "a": 1,
          "b": 2
        },
        "always_on": true
      }
    },
    "plan": {
      "id": "p-1",
      "version": 1
    },
    "updated_at": "2027-01-02T10:00:00.123456Z"
  },
  {
    "tenant_id": "01900000-0000-7000-8000-00000000000b",
    "version": 1,
    "status": "active",
    "status_reason": null,
    "products": {},
    "extensions": {
      "nagare": {
        "rate": null,
        "resource_limits": {},
        "windows": [
          {
            "from": "2027-01-02T10:00:00Z",
            "to": "2027-01-02T11:00:00Z"
          }
        ]
      },
      "other": {
        "rate": null,
        "resource_limits": {},
        "windows": []
      }
    },
    "updated_at": "2027-01-02T10:00:00Z"
  }
]
`

func buildFileRecords(t *testing.T) []Record {
	t.Helper()
	saoPaulo := time.FixedZone("-03", -3*60*60)
	end := windowStart.Add(time.Hour).In(saoPaulo)
	return []Record{
		{
			TenantID: parseTenantID(t, "01900000-0000-7000-8000-00000000000b"), Version: 1, Status: tenancy.StatusActive,
			Extensions: map[string]Extension{"nagare": {Windows: []Window{{From: windowStart.In(saoPaulo), To: &end}}}, "other": {}},
			UpdatedAt:  windowStart,
		},
		{
			TenantID: parseTenantID(t, "01900000-0000-7000-8000-00000000000a"), Version: 7, Status: tenancy.StatusActive, Kind: tenancy.KindSaaS,
			Products: map[string]tenancy.Entitlement{"kura": {}},
			Extensions: map[string]Extension{
				"nagare": {Rate: &tenancy.Rate{RPS: 5, Burst: 10}, ResourceLimits: map[string]int64{"b": 2, "a": 1}, AlwaysOn: true},
				"kiroku": {AlwaysOn: true},
			},
			Plan: &PlanRef{ID: "p-1", Version: 1}, UpdatedAt: windowStart.Add(123456 * time.Microsecond).In(saoPaulo),
		},
	}
}

func TestEncodeFileAlwaysWritesTheSameBytes(t *testing.T) {
	records := buildFileRecords(t)
	raw, err := EncodeFile(records)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != encodedFile {
		t.Fatalf("file = %s", raw)
	}
	if records[1].Kind != tenancy.KindSaaS || records[0].Products != nil {
		t.Fatalf("encoding changed the records: %+v", records)
	}

	slices.Reverse(records)
	reordered, err := EncodeFile(records)
	if err != nil || string(reordered) != encodedFile {
		t.Fatalf("another order gave another file: %v", err)
	}
	parsed, err := ParseFile(raw)
	if err != nil {
		t.Fatal(err)
	}
	again, err := EncodeFile(parsed)
	if err != nil || string(again) != encodedFile {
		t.Fatalf("a file read and written again changed: %v", err)
	}
}

func TestEncodeFileKeepsARecordWithoutTheBlock(t *testing.T) {
	records := buildFileRecords(t)[:1]
	records[0].Extensions = nil
	raw, err := EncodeFile(records)
	if err != nil || strings.Contains(string(raw), "extensions") {
		t.Fatalf("file = %s, %v", raw, err)
	}
}

func TestEncodeFileRefusesWhatAProductCouldNotUse(t *testing.T) {
	for name, change := range map[string]func([]Record){
		"byoc":      func(r []Record) { r[0].Kind = tenancy.KindBYOC },
		"platform":  func(r []Record) { r[0].Kind = tenancy.KindPlatform },
		"duplicate": func(r []Record) { r[0].TenantID = r[1].TenantID },
		"invalid":   func(r []Record) { r[0].Version = 0 },
	} {
		records := buildFileRecords(t)
		change(records)
		if _, err := EncodeFile(records); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
}
