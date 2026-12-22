package registry

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const byocTenant = "01900000-0000-7000-8000-0000000000b0"

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func buildTenantsFile(status string, version int) string {
	return `[{"tenant_id":"` + byocTenant + `","version":` + itoa(version) + `,"status":"` + status + `","status_reason":null,` +
		`"products":{"kura":{"rate":null,"resource_limits":{},"usage_blocked":false}},"updated_at":"2026-12-17T12:00:00Z"}]`
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestFileFeedLoadsAtStartAndAppliesChangesOnReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenants.json")
	writeFile(t, path, buildTenantsFile("active", 1))
	r := New()
	feed, err := NewFileFeed(FileConfig{Path: path, ReloadEvery: 20 * time.Millisecond}, r)
	if err != nil {
		t.Fatal(err)
	}
	if readyErr := feed.Ready(context.Background()); readyErr != nil {
		t.Fatal(readyErr)
	}
	gate, err := NewGate(r, "kura")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := ids.Parse(byocTenant)
	if _, err := gate.Resolve(context.Background(), id); err != nil {
		t.Fatalf("active tenant refused: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- feed.Run(ctx) }()

	writeFile(t, path, buildTenantsFile("suspended", 2))
	waitFor(t, func() bool { rec, _ := r.Lookup(id); return rec.Status == tenancy.StatusSuspended })
	if _, err := gate.Resolve(context.Background(), id); err == nil {
		t.Fatal("suspended tenant admitted")
	}

	writeFile(t, path, buildTenantsFile("active", 3))
	waitFor(t, func() bool { rec, _ := r.Lookup(id); return rec.Status == tenancy.StatusActive })

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestFileFeedKeepsTheLastGoodStateWhenTheFileBreaks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenants.json")
	writeFile(t, path, buildTenantsFile("active", 1))
	var logs bytes.Buffer
	r := New()
	feed, err := NewFileFeed(FileConfig{Path: path, ReloadEvery: 10 * time.Millisecond, Logger: slog.New(slog.NewTextHandler(&logs, nil))}, r)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, `[{"tenant_id":"`+byocTenant+`","version":2,"status":"frozen"}]`)
	if err := feed.Reload(context.Background()); err == nil {
		t.Fatal("invalid file accepted")
	}
	id, _ := ids.Parse(byocTenant)
	if rec, ok := r.Lookup(id); !ok || rec.Status != tenancy.StatusActive {
		t.Fatalf("registry lost the last good state: %+v", rec)
	}
}

func TestFileFeedRefusesToStartWithoutAGoodFile(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"not an array":   `{"tenant_id":"` + byocTenant + `"}`,
		"duplicate":      "[" + strings.Trim(buildTenantsFile("active", 1), "[]") + "," + strings.Trim(buildTenantsFile("active", 2), "[]") + "]",
		"invalid status": `[{"tenant_id":"` + byocTenant + `","version":1,"status":"frozen"}]`,
	}
	for name, content := range cases {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".json")
		writeFile(t, path, content)
		if _, err := NewFileFeed(FileConfig{Path: path}, New()); err == nil {
			t.Errorf("%s: feed started", name)
		}
	}
	if _, err := NewFileFeed(FileConfig{Path: filepath.Join(dir, "missing.json")}, New()); err == nil {
		t.Error("missing file: feed started")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met in 5s")
}
