package outagetest

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTheServerIsUnreachableOnlyDuringTheOutage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "up") }))
	defer server.Close()
	proxy, proxied := StartForURL(t, server.URL)
	read := func() (string, error) {
		resp, err := http.Get(proxied)
		if err != nil {
			return "", err
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		return string(body), err
	}

	if body, err := read(); err != nil || body != "up" {
		t.Fatalf("before: %q, %v", body, err)
	}
	proxy.Cut()
	for range 2 {
		if body, err := read(); err == nil {
			t.Fatalf("during: %q", body)
		}
	}
	proxy.Restore()
	if body, err := read(); err != nil || body != "up" {
		t.Fatalf("after: %q, %v", body, err)
	}
}
