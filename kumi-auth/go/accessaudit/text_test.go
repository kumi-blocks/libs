package accessaudit_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

// readRequestPath serves target through a ServeMux and answers the path a handler sees.
func readRequestPath(t *testing.T, target string) string {
	t.Helper()
	var path string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/balances/{id}", func(_ http.ResponseWriter, r *http.Request) { path = r.URL.Path })
	mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
	if path == "" {
		t.Fatalf("%q reached no route", target)
	}
	return path
}

func TestRecorderCleansThePathOfTheRequest(t *testing.T) {
	long := strings.Repeat("a", 5000)
	cases := map[string]struct{ target, want string }{
		"plain":               {"/v1/balances/kura:conta%20ção", "/v1/balances/kura:conta ção"},
		"nul":                 {"/v1/balances/%00", "/v1/balances/%00"},
		"control characters":  {"/v1/balances/a%0Ab%7F%C2%85", "/v1/balances/a%0Ab%7F%C2%85"},
		"invalid utf-8":       {"/v1/balances/x%FFy%E3%81", "/v1/balances/x%FFy%E3%81"},
		"replacement as sent": {"/v1/balances/%EF%BF%BD", "/v1/balances/\uFFFD"},
		"too long":            {"/v1/balances/" + long, "/v1/balances/" + long[:1024-len("/v1/balances/…")] + "…"},
		"cut on a character":  {"/v1/balances/" + strings.Repeat("%E3%81%82", 1000), "/v1/balances/" + strings.Repeat("あ", 336) + "…"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, handler := newRecorder(t, time.Now())
			a := buildAccess(http.StatusForbidden, "KUMI-0004")
			a.Path = readRequestPath(t, tc.target)
			r.RecordAccess(context.Background(), a)
			attrs := readAttrs(handler.records[0])
			if got := attrs["url.path"].String(); got != tc.want {
				t.Fatalf("url.path = %q, want %q", got, tc.want)
			}
			if got := attrs["http.route"].String(); got != "/v1/balances/{id}" {
				t.Fatalf("http.route = %q", got)
			}
		})
	}
}

func TestRecorderBoundsEveryFieldOfTheCaller(t *testing.T) {
	hostile := "\x00\xff\n" + strings.Repeat("z", 1<<16)
	r, handler := newRecorder(t, time.Now())
	a := buildAccess(http.StatusForbidden, hostile)
	a.Method, a.Path, a.ClientIP = hostile, hostile, hostile
	a.Claims.Subject, a.Claims.ClientID, a.Claims.TokenID = hostile, hostile, hostile
	r.RecordAccess(context.Background(), a)

	for key, value := range readAttrs(handler.records[0]) {
		text := value.String()
		if !utf8.ValidString(text) || strings.ContainsFunc(text, unicode.IsControl) || len(text) > 1024 {
			t.Errorf("%s = %d bytes, %.40q", key, len(text), text)
		}
	}
}

func TestRecorderOmitsTheRouteOfARequestThatMatchedNone(t *testing.T) {
	r, handler := newRecorder(t, time.Now())
	a := buildAccess(http.StatusForbidden, "KUMI-0004")
	a.Route = auth.RouteInfo{}
	r.RecordAccess(context.Background(), a)
	if _, ok := readAttrs(handler.records[0])["http.route"]; ok {
		t.Fatal("http.route without a route")
	}
}
