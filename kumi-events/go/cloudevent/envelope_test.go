package cloudevent_test

import (
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/twmb/franz-go/pkg/kgo"
)

func buildHeaders(pairs ...string) []kgo.RecordHeader {
	var headers []kgo.RecordHeader
	for i := 0; i < len(pairs); i += 2 {
		headers = append(headers, kgo.RecordHeader{Key: pairs[i], Value: []byte(pairs[i+1])})
	}
	return headers
}

func TestReadEnvelope(t *testing.T) {
	tenant := ids.NewV7()
	at := time.Date(2027, 1, 2, 10, 0, 0, 123000000, time.UTC)
	cases := map[string]struct {
		headers []kgo.RecordHeader
		want    cloudevent.Envelope
	}{
		"complete": {
			buildHeaders("ce_type", "kura.account.created.v1", "ce_tenantid", tenant.String(), "ce_time", at.Format(time.RFC3339Nano), "kumi_operator", "true"),
			cloudevent.Envelope{Type: "kura.account.created.v1", TenantID: tenant, Time: at, ByOperator: true},
		},
		"nothing":        {nil, cloudevent.Envelope{}},
		"malformed":      {buildHeaders("ce_tenantid", "acme", "ce_time", "yesterday", "kumi_operator", "false"), cloudevent.Envelope{}},
		"operator as ce": {buildHeaders("ce_kumi_operator", "true"), cloudevent.Envelope{}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			record := &kgo.Record{Topic: "projector.retry", Headers: tc.headers}
			if got := cloudevent.ReadEnvelope(record); got != tc.want {
				t.Fatalf("envelope = %+v, want %+v", got, tc.want)
			}
		})
	}
}
