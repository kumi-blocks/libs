package consumer

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

func TestRouterSendsEachTypeToItsHandlerAndSkipsUnknownTypes(t *testing.T) {
	var handled []string
	record := func(name string) Handler {
		return func(_ context.Context, e cloudevent.Event) error {
			handled = append(handled, name+":"+e.Type)
			return nil
		}
	}
	router, err := NewRouter(map[string]Handler{
		"kura.hold.created.v1":  record("created"),
		"kura.hold.canceled.v1": record("canceled"),
	}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}

	for _, eventType := range []string{"kura.hold.created.v1", "kura.hold.created.v2", "kura.hold.canceled.v1"} {
		if err := router.HandleEvent(context.Background(), cloudevent.Event{Type: eventType}); err != nil {
			t.Fatal(err)
		}
	}

	if !slices.Equal(handled, []string{"created:kura.hold.created.v1", "canceled:kura.hold.canceled.v1"}) {
		t.Fatalf("handled = %v", handled)
	}
	if !slices.Equal(router.ListTypes(), []string{"kura.hold.canceled.v1", "kura.hold.created.v1"}) {
		t.Fatalf("types = %v", router.ListTypes())
	}
}

func TestRouterReturnsTheHandlerError(t *testing.T) {
	cause := errors.New("boom")
	router, err := NewRouter(map[string]Handler{"kura.hold.created.v1": func(context.Context, cloudevent.Event) error { return cause }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := router.HandleEvent(context.Background(), cloudevent.Event{Type: "kura.hold.created.v1"}); !errors.Is(err, cause) {
		t.Fatalf("err = %v", err)
	}
}

func TestRouterRejectsInvalidRoutes(t *testing.T) {
	cases := map[string]map[string]Handler{
		"empty":        {},
		"invalid type": {"hold.created": func(context.Context, cloudevent.Event) error { return nil }},
		"nil handler":  {"kura.hold.created.v1": nil},
	}
	for name, handlers := range cases {
		if _, err := NewRouter(handlers, nil); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}
