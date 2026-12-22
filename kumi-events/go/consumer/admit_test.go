package consumer

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/internal/tracetesting"
)

type countingDeduper struct{ calls atomic.Int64 }

func (d *countingDeduper) ProcessOnce(ctx context.Context, _ string, _ ids.UUID, effect func(context.Context) error) (bool, error) {
	d.calls.Add(1)
	return false, effect(ctx)
}

// installMetricReader sets the meter provider once for the package: the counters stay bound to the first one.
var installMetricReader = sync.OnceValue(func() *sdkmetric.ManualReader {
	reader := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	return reader
})

// readCounter answers the points of a counter by the value of one attribute.
func readCounter(t *testing.T, name string, key attribute.Key) map[string]int64 {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := installMetricReader().Collect(context.Background(), &data); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != name {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				value, _ := point.Attributes.Value(key)
				counts[value.AsString()] += point.Value
			}
		}
	}
	return counts
}

func TestARefusedRecordOnlyMovesTheOffset(t *testing.T) {
	spans := tracetesting.RecordSpans(t)
	installMetricReader()
	producer, deduper := &fakeProducer{}, &countingDeduper{}
	handled := 0
	p := buildProcessor(t, producer, func(context.Context, cloudevent.Event) error { handled++; return nil })
	p.deduper = deduper
	p.cfg.Extension = "kiroku"
	p.cfg.Admit = func(record *kgo.Record) bool {
		return cloudevent.ReadEnvelope(record).Type == "kura.account.created.v1"
	}
	c := &Consumer{processor: *p}

	admitted, unreadable := buildRecord(t, tenantID), &kgo.Record{Topic: "kura.accounts", Partition: 3, Offset: 43}
	replay := buildRecord(t, tenantID)
	replay.Topic, replay.Offset = BuildRetryTopic("projector"), 44
	fetches := kgo.Fetches{{Topics: []kgo.FetchTopic{{Topic: "kura.accounts", Partitions: []kgo.FetchPartition{{
		Partition: 3, Records: []*kgo.Record{admitted, unreadable, replay},
	}}}}}}
	processed := c.processFetches(context.Background(), fetches)

	if len(processed) != 3 {
		t.Fatalf("%d offsets move, want 3", len(processed))
	}
	if handled != 2 || deduper.calls.Load() != 2 || len(producer.records) != 0 {
		t.Fatalf("handled %d, deduplicated %d, dead letters %d", handled, deduper.calls.Load(), len(producer.records))
	}
	if got := len(spans.Ended()); got != 2 {
		t.Fatalf("spans = %d, want only those of the admitted records", got)
	}
	if got := readCounter(t, "kumi.events.refused", "kumi.extension"); got["kiroku"] != 1 || len(got) != 1 {
		t.Fatalf("refused = %v", got)
	}
}

func buildWaitingConsumer(t *testing.T, waitReady func(context.Context) error) (*Consumer, *atomic.Int64) {
	t.Helper()
	var dials atomic.Int64
	dialer := func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("no broker")
	}
	c, err := New(Config{
		Name: "projector", Brokers: []string{"localhost:1"}, Topics: []string{"t"}, Tenants: fakeResolver{}, WaitReady: waitReady,
		ClientOptions: []kgo.Opt{kgo.Dialer(dialer)},
	}, NewMemoryDeduper(), func(context.Context, cloudevent.Event) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	return c, &dials
}

func TestRunDoesNotReachTheBrokerBeforeItIsReady(t *testing.T) {
	loaded := make(chan struct{})
	c, dials := buildWaitingConsumer(t, func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-loaded:
			return nil
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()

	time.Sleep(100 * time.Millisecond)
	if got := dials.Load(); got != 0 {
		t.Fatalf("%d connections before the registry loaded", got)
	}
	close(loaded)
	deadline := time.Now().Add(5 * time.Second)
	for dials.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if dials.Load() == 0 {
		t.Fatal("no connection after the registry loaded")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRunEndsWhenItNeverGetsReady(t *testing.T) {
	c, _ := buildWaitingConsumer(t, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Run(ctx); err != nil {
		t.Fatalf("shutdown while waiting = %v", err)
	}
	broken := errors.New("registry broke")
	c, dials := buildWaitingConsumer(t, func(context.Context) error { return broken })
	if err := c.Run(context.Background()); !errors.Is(err, broken) || dials.Load() != 0 {
		t.Fatalf("run = %v, connections = %d", err, dials.Load())
	}
}

func TestAdmitNeedsTheExtensionItCountsUnder(t *testing.T) {
	base := Config{Name: "projector", Brokers: []string{"localhost:1"}, Topics: []string{"t"}, Tenants: fakeResolver{}}
	withoutName, withoutAdmit := base, base
	withoutName.Admit = func(*kgo.Record) bool { return true }
	withoutAdmit.Extension = "kiroku"
	for _, cfg := range []Config{withoutName, withoutAdmit} {
		if _, err := New(cfg, NewMemoryDeduper(), func(context.Context, cloudevent.Event) error { return nil }); err == nil {
			t.Errorf("config accepted: %+v", cfg)
		}
	}
}
