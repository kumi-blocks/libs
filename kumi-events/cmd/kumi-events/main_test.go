package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func noEnv(string) (string, bool) { return "", false }

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "events.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readFixture(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "go", "asyncapi", "testdata", "kura-events.v1.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestAsyncAPICommands(t *testing.T) {
	fixture := writeFile(t, readFixture(t))
	cases := map[string]struct {
		args []string
		want string
	}{
		"lint":         {[]string{"asyncapi", "lint", fixture}, "ok"},
		"diff":         {[]string{"asyncapi", "diff", fixture, fixture}, "no breaking changes"},
		"topics yaml":  {[]string{"asyncapi", "topics", fixture}, "name: kura-projector.retry"},
		"topics json":  {[]string{"asyncapi", "topics", "-format", "json", fixture}, `"name": "kura.hold.v1"`},
		"catalog json": {[]string{"asyncapi", "catalog", fixture}, `"type": "kura.hold.created.v2"`},
	}
	for name, tc := range cases {
		var out bytes.Buffer
		if err := run(context.Background(), tc.args, noEnv, &out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("%s: output = %s", name, out.String())
		}
	}
}

func TestAsyncAPIDiffFailsOnABreakingChange(t *testing.T) {
	base := readFixture(t)
	head := strings.Replace(base, "        - amount\n        - status\n", "        - amount\n", 1)
	if head == base {
		t.Fatal("fixture did not change")
	}
	err := run(context.Background(), []string{"asyncapi", "diff", writeFile(t, base), writeFile(t, head)}, noEnv, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "status") {
		t.Fatalf("err = %v", err)
	}
}

func TestUsageErrors(t *testing.T) {
	cases := [][]string{
		nil,
		{"asyncapi"},
		{"asyncapi", "unknown"},
		{"asyncapi", "lint"},
		{"asyncapi", "diff", "one"},
		{"asyncapi", "catalog"},
		{"dlq", "list"},
		{"outbox", "requeue", "-tenant", "x"},
	}
	for _, args := range cases {
		if err := run(context.Background(), args, noEnv, &bytes.Buffer{}); !errors.Is(err, errUsage) {
			t.Errorf("%v: err = %v", args, err)
		}
	}
	if err := run(context.Background(), []string{"dlq", "list", "-group", "g"}, noEnv, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "KAFKA_BROKERS") {
		t.Fatalf("err = %v", err)
	}
	if err := run(context.Background(), []string{"asyncapi", "topics", "-format", "xml", writeFile(t, readFixture(t))}, noEnv, &bytes.Buffer{}); err == nil {
		t.Fatal("unknown format accepted")
	}
	if err := run(context.Background(), []string{"outbox", "requeue", "-tenant", "01900000-0000-7000-8000-000000000001", "-schema", "s"}, noEnv, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("err = %v", err)
	}
}

func TestSplitList(t *testing.T) {
	if got := splitList(" a, ,b "); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("got = %v", got)
	}
}
