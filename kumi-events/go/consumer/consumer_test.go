package consumer

import (
	"context"
	"testing"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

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
