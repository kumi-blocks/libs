package consumer

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

// Router sends each event to the handler of its type and skips the types it does not know, so a new major
// version can share a topic with the old one without breaking the consumers that read only the old one.
type Router struct {
	handlers map[string]Handler
	logger   *slog.Logger
}

func NewRouter(handlers map[string]Handler, logger *slog.Logger) (*Router, error) {
	if len(handlers) == 0 {
		return nil, fmt.Errorf("consumer: router needs at least one handler")
	}
	for eventType, handler := range handlers {
		if _, err := cloudevent.ParseType(eventType); err != nil {
			return nil, fmt.Errorf("consumer: router: %w", err)
		}
		if handler == nil {
			return nil, fmt.Errorf("consumer: router: nil handler for %s", eventType)
		}
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Router{handlers: maps.Clone(handlers), logger: logger}, nil
}

func (r *Router) HandleEvent(ctx context.Context, event cloudevent.Event) error {
	handler, ok := r.handlers[event.Type]
	if !ok {
		r.logger.DebugContext(ctx, "event type not handled, skipped", "event_id", event.ID.String(), "event_type", event.Type)
		return nil
	}
	return handler(ctx, event)
}

func (r *Router) ListTypes() []string {
	return slices.Sorted(maps.Keys(r.handlers))
}
