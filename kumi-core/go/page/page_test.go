package page

import (
	"encoding/json"
	"net/url"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

func TestParseQueryReadsLimitAndCursor(t *testing.T) {
	filters := Filters{"ledger_id": "l1"}
	id := ids.NewV7()
	values := url.Values{"limit": {"10"}, "cursor": {EncodeCursor(Cursor{ID: id}, HashFilters(filters))}}
	req, err := ParseQuery(values, filters)
	if err != nil || req.Limit != 10 || req.After == nil || req.After.ID != id || req.FetchLimit() != 11 {
		t.Fatalf("req = %+v, err = %v", req, err)
	}
	first, err := ParseQuery(url.Values{}, nil)
	if err != nil || first.Limit != DefaultLimit || first.After != nil {
		t.Fatalf("first page = %+v, err = %v", first, err)
	}
}

func TestInvalidLimitWinsOverCursor(t *testing.T) {
	if _, err := ParseRequest("0", "%%%", nil); err == nil {
		t.Fatal("expected an error")
	}
}

func TestInfoMatchesTheResponseEnvelope(t *testing.T) {
	cases := map[string]struct {
		page Page[int]
		want string
	}{
		"last page": {Page[int]{Items: []int{1}}, `{"has_more":false}`},
		"more":      {Page[int]{Items: []int{1}, HasMore: true, NextCursor: "abc"}, `{"next_cursor":"abc","has_more":true}`},
	}
	for label, tc := range cases {
		got, err := json.Marshal(tc.page.Info())
		if err != nil || string(got) != tc.want {
			t.Errorf("%s: %s, %v", label, got, err)
		}
	}
}

func TestCursorKeepsSortKeysThatNeedEscaping(t *testing.T) {
	cursor := Cursor{Key: `2026-12-13T18:55:54.079Z "<&>"`, ID: ids.NewV7()}
	got, err := DecodeCursor(EncodeCursor(cursor, "h"), "h")
	if err != nil || got != cursor {
		t.Fatalf("got %+v, err = %v", got, err)
	}
}
