package consumer

import (
	"context"
	"testing"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

func TestNewRejectsIncompleteConfiguration(t *testing.T) {
	handler := func(context.Context, cloudevent.Event) error { return nil }
	valid := Config{Name: "projector", Brokers: []string{"localhost:1"}, Topics: []string{"t"}, Tenants: fakeResolver{}}

	for name, mutate := range map[string]func(*Config){
		"name":    func(c *Config) { c.Name = "" },
		"brokers": func(c *Config) { c.Brokers = nil },
		"topics":  func(c *Config) { c.Topics = nil },
		"tenants": func(c *Config) { c.Tenants = nil },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := valid
			mutate(&cfg)
			if _, err := New(cfg, NewMemoryDeduper(), handler); err == nil {
				t.Fatal("expected error")
			}
		})
	}
	if _, err := New(valid, nil, handler); err == nil {
		t.Error("nil deduper accepted")
	}
	if _, err := New(valid, NewMemoryDeduper(), nil); err == nil {
		t.Error("nil handler accepted")
	}
}

func TestRunReturnsWhenTheContextIsCancelled(t *testing.T) {
	c, err := New(Config{Name: "projector", Brokers: []string{"localhost:1"}, Topics: []string{"t"}, Tenants: fakeResolver{}},
		NewMemoryDeduper(), func(context.Context, cloudevent.Event) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := c.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if c.Name() != "projector" {
		t.Errorf("name = %q", c.Name())
	}
}
