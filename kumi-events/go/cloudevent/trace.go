package cloudevent

import (
	"context"
	"slices"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/propagation"
)

var traceContext = propagation.TraceContext{}

type recordCarrier struct {
	record *kgo.Record
}

func (c recordCarrier) Get(key string) string {
	for _, h := range c.record.Headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

func (c recordCarrier) Set(key, value string) {
	c.record.Headers = slices.DeleteFunc(c.record.Headers, func(h kgo.RecordHeader) bool { return h.Key == key })
	c.record.Headers = append(c.record.Headers, kgo.RecordHeader{Key: key, Value: []byte(value)})
}

func (c recordCarrier) Keys() []string {
	keys := make([]string, 0, len(c.record.Headers))
	for _, h := range c.record.Headers {
		keys = append(keys, h.Key)
	}
	return keys
}

func InjectTrace(ctx context.Context, record *kgo.Record) {
	traceContext.Inject(ctx, recordCarrier{record})
}

func ExtractTrace(ctx context.Context, record *kgo.Record) context.Context {
	return traceContext.Extract(ctx, recordCarrier{record})
}

func BuildTraceHeaders(ctx context.Context) map[string]string {
	headers := propagation.MapCarrier{}
	traceContext.Inject(ctx, headers)
	return headers
}
