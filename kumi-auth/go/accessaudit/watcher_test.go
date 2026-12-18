package accessaudit

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/twmb/franz-go/pkg/kgo"
)

func TestWatcherAppliesNewerSettingsAndTombstones(t *testing.T) {
	w, err := NewWatcher(WatcherConfig{Brokers: []string{"127.0.0.1:1"}, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	tenant, other := ids.NewV7(), ids.NewV7()
	apply := func(r *kgo.Record) error { return w.applyRecord(r) }

	if got := w.ReadPolicy(tenant); got != ReadsSensitive {
		t.Fatalf("default = %s", got)
	}
	steps := []struct {
		record *kgo.Record
		want   ReadPolicy
	}{
		{BuildSettingsRecord(SettingsTopic, ids.NewV7(), Settings{TenantID: tenant, AccessReads: ReadsNone, Version: 2}), ReadsNone},
		{BuildSettingsRecord(SettingsTopic, ids.NewV7(), Settings{TenantID: tenant, AccessReads: ReadsAll, Version: 1}), ReadsNone},
		{BuildSettingsRecord(SettingsTopic, ids.NewV7(), Settings{TenantID: tenant, AccessReads: ReadsAll, Version: 3}), ReadsAll},
		{&kgo.Record{Key: []byte(BuildSettingsKey(tenant))}, ReadsSensitive},
	}
	for i, step := range steps {
		if err := apply(step.record); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if got := w.ReadPolicy(tenant); got != step.want {
			t.Fatalf("step %d: policy = %s, want %s", i, got, step.want)
		}
	}
	if got := w.ReadPolicy(other); got != ReadsSensitive {
		t.Fatalf("other tenant = %s", got)
	}
}

func TestWatcherSkipsInvalidRecords(t *testing.T) {
	w, err := NewWatcher(WatcherConfig{Brokers: []string{"127.0.0.1:1"}})
	if err != nil {
		t.Fatal(err)
	}
	tenant := ids.NewV7()
	valid := func() *kgo.Record {
		return BuildSettingsRecord(SettingsTopic, ids.NewV7(), Settings{TenantID: tenant, AccessReads: ReadsAll, Version: 1})
	}
	cases := map[string]func(*kgo.Record){
		"key":          func(r *kgo.Record) { r.Key = []byte("x") },
		"other tenant": func(r *kgo.Record) { r.Key = []byte(BuildSettingsKey(ids.NewV7())) },
		"not an event": func(r *kgo.Record) { r.Headers = nil },
		"other type":   func(r *kgo.Record) { r.Headers[3].Value = []byte("kiroku.settings.deleted.v1") },
		"bad policy":   func(r *kgo.Record) { r.Value = []byte(`{"tenant_id":"` + tenant.String() + `","access_reads":"some"}`) },
		"no policy":    func(r *kgo.Record) { r.Value = []byte(`{"tenant_id":"` + tenant.String() + `"}`) },
		"broken json":  func(r *kgo.Record) { r.Value = []byte(`{`) },
	}
	for name, mutate := range cases {
		r := valid()
		mutate(r)
		if err := w.applyRecord(r); err == nil {
			t.Errorf("%s: accepted", name)
		} else if name != "not an event" && name != "key" && !errors.Is(err, ErrInvalidSettings) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if got := w.ReadPolicy(tenant); got != ReadsSensitive {
		t.Fatalf("policy after invalid records = %s", got)
	}
	if _, err := NewWatcher(WatcherConfig{}); err == nil {
		t.Fatal("watcher without brokers accepted")
	}
	if _, err := NewWatcher(WatcherConfig{Brokers: []string{"x"}, DefaultReads: "some"}); err == nil {
		t.Fatal("invalid default accepted")
	}
}
