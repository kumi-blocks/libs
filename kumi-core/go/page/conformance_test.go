package page

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"go.yaml.in/yaml/v3"
)

type paginationSuite struct {
	Limit []struct {
		Raw   string `yaml:"raw"`
		OK    bool   `yaml:"ok"`
		Value int    `yaml:"value"`
	} `yaml:"limit"`
	FilterHash []struct {
		Filters Filters `yaml:"filters"`
		Hash    string  `yaml:"hash"`
	} `yaml:"filter_hash"`
	CursorEncode []struct {
		Name    string  `yaml:"name"`
		Key     string  `yaml:"key"`
		ID      string  `yaml:"id"`
		Filters Filters `yaml:"filters"`
		Cursor  string  `yaml:"cursor"`
	} `yaml:"cursor_encode"`
	CursorDecode []struct {
		Name    string  `yaml:"name"`
		Cursor  string  `yaml:"cursor"`
		Filters Filters `yaml:"filters"`
		OK      bool    `yaml:"ok"`
		Key     string  `yaml:"key"`
		ID      string  `yaml:"id"`
	} `yaml:"cursor_decode"`
	Build []struct {
		Rows    int  `yaml:"rows"`
		Limit   int  `yaml:"limit"`
		Items   int  `yaml:"items"`
		HasMore bool `yaml:"has_more"`
	} `yaml:"build"`
}

func loadPaginationSuite(t *testing.T) paginationSuite {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "conformance", "pagination.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var s paginationSuite
	if err := yaml.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestConformanceLimit(t *testing.T) {
	for _, tc := range loadPaginationSuite(t).Limit {
		limit, err := ParseLimit(tc.Raw)
		if tc.OK {
			if err != nil || limit != tc.Value {
				t.Errorf("limit %q: got %d, %v; want %d", tc.Raw, limit, err, tc.Value)
			}
			continue
		}
		e, ok := errs.As(err)
		if !ok || e.Code() != errs.ValidationFailed.Code || len(e.Fields()) != 1 || e.Fields()[0].Field != "limit" || e.Fields()[0].Code != errs.InvalidField.Code {
			t.Errorf("limit %q: err = %v", tc.Raw, err)
		}
	}
}

func TestConformanceFilterHash(t *testing.T) {
	for _, tc := range loadPaginationSuite(t).FilterHash {
		if got := HashFilters(tc.Filters); got != tc.Hash {
			t.Errorf("filters %v: hash %s, want %s", tc.Filters, got, tc.Hash)
		}
	}
}

func TestConformanceCursorEncode(t *testing.T) {
	for _, tc := range loadPaginationSuite(t).CursorEncode {
		id, err := ids.Parse(tc.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got := EncodeCursor(Cursor{Key: tc.Key, ID: id}, HashFilters(tc.Filters)); got != tc.Cursor {
			t.Errorf("%s: cursor %s, want %s", tc.Name, got, tc.Cursor)
		}
	}
}

func TestConformanceCursorDecode(t *testing.T) {
	for _, tc := range loadPaginationSuite(t).CursorDecode {
		req, err := ParseRequest("", tc.Cursor, tc.Filters)
		if !tc.OK {
			if !errs.HasCode(err, errs.InvalidCursor) {
				t.Errorf("%s: err = %v", tc.Name, err)
			}
			continue
		}
		if err != nil || req.After == nil || req.After.Key != tc.Key || req.After.ID.String() != tc.ID {
			t.Errorf("%s: after = %+v, err = %v", tc.Name, req.After, err)
		}
	}
}

func TestConformanceBuild(t *testing.T) {
	for _, tc := range loadPaginationSuite(t).Build {
		rows := make([]ids.UUID, tc.Rows)
		for i := range rows {
			rows[i] = ids.NewV7()
		}
		req := Request{Limit: tc.Limit, FilterHash: HashFilters(nil)}
		p := Build(rows, req, func(id ids.UUID) Cursor { return Cursor{ID: id} })
		label := fmt.Sprintf("rows=%d limit=%d", tc.Rows, tc.Limit)
		if len(p.Items) != tc.Items || p.HasMore != tc.HasMore || (p.NextCursor != "") != tc.HasMore {
			t.Errorf("%s: items %d, has_more %v, next %q", label, len(p.Items), p.HasMore, p.NextCursor)
			continue
		}
		if !tc.HasMore {
			continue
		}
		next, err := DecodeCursor(p.NextCursor, req.FilterHash)
		if err != nil || next.ID != p.Items[len(p.Items)-1] {
			t.Errorf("%s: next cursor points to %s, err = %v", label, next.ID, err)
		}
	}
}
