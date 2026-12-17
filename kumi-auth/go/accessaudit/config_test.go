package accessaudit_test

import (
	"log/slog"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/libs/kumi-auth/go/accessaudit"
)

func TestModeAcceptsOnlyTheKnownValues(t *testing.T) {
	for _, s := range []string{"kiroku", "off", "sensitive", "all"} {
		var m accessaudit.Mode
		if err := m.UnmarshalText([]byte(s)); err != nil || string(m) != s {
			t.Errorf("%s: %v, %v", s, m, err)
		}
	}
	var m accessaudit.Mode
	if err := m.UnmarshalText([]byte("none")); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

func TestNewSourceBuildsTheConfiguredSource(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	tenant := ids.NewV7()
	static := map[accessaudit.Mode]accessaudit.ReadPolicy{
		accessaudit.ModeOff:       accessaudit.ReadsNone,
		"":                        accessaudit.ReadsNone,
		accessaudit.ModeSensitive: accessaudit.ReadsSensitive,
		accessaudit.ModeAll:       accessaudit.ReadsAll,
	}
	for mode, want := range static {
		source, watcher, err := accessaudit.NewSource(accessaudit.Config{AccessReads: mode}, nil, logger)
		if err != nil || watcher != nil || source.ReadPolicy(tenant) != want {
			t.Errorf("%q: source = %v, watcher = %v, err = %v", mode, source, watcher, err)
		}
	}
	if _, _, err := accessaudit.NewSource(accessaudit.Config{AccessReads: accessaudit.ModeKiroku}, nil, logger); err == nil {
		t.Fatal("kiroku without brokers accepted")
	}
	if _, _, err := accessaudit.NewSource(accessaudit.Config{AccessReads: "other"}, nil, logger); err == nil {
		t.Fatal("unknown mode accepted")
	}
	cfg := accessaudit.Config{AccessReads: accessaudit.ModeKiroku, DefaultReads: accessaudit.ReadsAll}
	source, watcher, err := accessaudit.NewSource(cfg, []string{"127.0.0.1:1"}, logger)
	if err != nil || watcher == nil || source != accessaudit.PolicySource(watcher) {
		t.Fatalf("kiroku: source = %v, watcher = %v, err = %v", source, watcher, err)
	}
	if source.ReadPolicy(tenant) != accessaudit.ReadsAll {
		t.Fatal("an unknown tenant must take the default")
	}
	if watcher.Name() == "" {
		t.Fatal("watcher has no name")
	}
}
