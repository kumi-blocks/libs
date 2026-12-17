// Package page implements the cursor pagination of ADR-0003, independent of the transport:
// HTTP reads limit and cursor, gRPC reads page_size and page_token, and both get the same rules.
package page

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const (
	DefaultLimit  = 50
	MaxLimit      = 200
	CursorVersion = 1

	limitField = "limit"
)

var limitPattern = regexp.MustCompile(`^[1-9][0-9]{0,2}$`)

type Filters map[string]string

type Cursor struct {
	Key string
	ID  ids.UUID
}

type Request struct {
	Limit      int
	After      *Cursor
	FilterHash string
}

type Page[T any] struct {
	Items      []T
	HasMore    bool
	NextCursor string
}

type Info struct {
	NextCursor *string `json:"next_cursor,omitempty"`
	HasMore    bool    `json:"has_more"`
}

type encodedCursor struct {
	Version int    `json:"v"`
	Key     string `json:"k"`
	ID      string `json:"id"`
	Filters string `json:"f"`
}

func ParseRequest(limitRaw, cursorRaw string, filters Filters) (Request, error) {
	limit, err := ParseLimit(limitRaw)
	if err != nil {
		return Request{}, err
	}
	req := Request{Limit: limit, FilterHash: HashFilters(filters)}
	if cursorRaw != "" {
		cursor, err := DecodeCursor(cursorRaw, req.FilterHash)
		if err != nil {
			return Request{}, err
		}
		req.After = &cursor
	}
	return req, nil
}

func ParseQuery(values url.Values, filters Filters) (Request, error) {
	return ParseRequest(values.Get("limit"), values.Get("cursor"), filters)
}

func ParseLimit(raw string) (int, error) {
	if raw == "" {
		return DefaultLimit, nil
	}
	limit, err := strconv.Atoi(raw)
	if !limitPattern.MatchString(raw) || err != nil || limit > MaxLimit {
		return 0, errs.New(errs.ValidationFailed, "invalid page limit").WithFields(errs.FieldError{
			Field: limitField, Code: errs.InvalidField.Code, Message: "must be an integer between 1 and " + strconv.Itoa(MaxLimit),
		})
	}
	return limit, nil
}

// HashFilters length-prefixes each sorted key and value, so that no two filter sets share an input.
// Empty values count as absent.
func HashFilters(filters Filters) string {
	keys := make([]string, 0, len(filters))
	for key, value := range filters {
		if value != "" {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	var canonical []byte
	for _, key := range keys {
		canonical = appendLengthPrefixed(canonical, key)
		canonical = appendLengthPrefixed(canonical, filters[key])
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:8])
}

func appendLengthPrefixed(dst []byte, value string) []byte {
	dst = strconv.AppendInt(dst, int64(len(value)), 10)
	dst = append(dst, ':')
	return append(dst, value...)
}

func EncodeCursor(cursor Cursor, filterHash string) string {
	raw, err := json.Marshal(encodedCursor{Version: CursorVersion, Key: cursor.Key, ID: cursor.ID.String(), Filters: filterHash})
	if err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func DecodeCursor(raw, filterHash string) (Cursor, error) {
	invalid := errs.New(errs.InvalidCursor, "the cursor is not valid for this request")
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	if err != nil {
		return Cursor{}, invalid
	}
	var c encodedCursor
	if err = json.Unmarshal(decoded, &c); err != nil || c.Version != CursorVersion || c.Filters != filterHash {
		return Cursor{}, invalid
	}
	id, err := ids.Parse(c.ID)
	if err != nil {
		return Cursor{}, invalid
	}
	return Cursor{Key: c.Key, ID: id}, nil
}

// Build expects up to req.Limit+1 items in page order: the extra one only signals that there is a next page.
func Build[T any](items []T, req Request, cursorOf func(T) Cursor) Page[T] {
	if len(items) <= req.Limit {
		return Page[T]{Items: items}
	}
	items = items[:req.Limit]
	return Page[T]{Items: items, HasMore: true, NextCursor: EncodeCursor(cursorOf(items[len(items)-1]), req.FilterHash)}
}

func (r Request) FetchLimit() int {
	return r.Limit + 1
}

func (p Page[T]) Info() Info {
	info := Info{HasMore: p.HasMore}
	if p.HasMore {
		next := p.NextCursor
		info.NextCursor = &next
	}
	return info
}
