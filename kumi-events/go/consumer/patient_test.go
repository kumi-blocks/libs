package consumer

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

var errDatabaseDown = errors.New("database down")

func isDatabaseDown(err error) bool { return errors.Is(err, errDatabaseDown) }

func buildPatientProcessor(t *testing.T, group string, producer *fakeProducer, handler Handler) *processor {
	t.Helper()
	p := buildProcessor(t, producer, handler)
	p.cfg.Name = group
	p.deadLetters = p.newDeadLetterWriter(producer)
	p.deduper = NewPatientDeduper(NewMemoryDeduper(), isDatabaseDown, slog.New(slog.DiscardHandler))
	return p
}

func readGroupCounter(t *testing.T, name, group string) int64 {
	t.Helper()
	return readCounter(t, name, attribute.Key("messaging.consumer.group.name"))[group]
}

func buildFetches(records ...*kgo.Record) kgo.Fetches {
	return kgo.Fetches{{Topics: []kgo.FetchTopic{{Topic: "kura.accounts", Partitions: []kgo.FetchPartition{{Partition: 3, Records: records}}}}}}
}

func TestAnEventWaitsForTheDatabaseAsLongAsItTakes(t *testing.T) {
	installMetricReader()
	first, second := buildRecord(t, tenantID), buildRecord(t, tenantID)
	synctest.Test(t, func(t *testing.T) {
		const group = "patient-outage"
		started, tries, duringOutage := time.Now(), 0, int64(0)
		producer := &fakeProducer{}
		var applied []ids.UUID
		p := buildPatientProcessor(t, group, producer, func(_ context.Context, e cloudevent.Event) error {
			tries++
			if time.Since(started) < 24*time.Hour {
				duringOutage = readGroupCounter(t, "kumi.events.waiting", group)
				return errDatabaseDown
			}
			applied = append(applied, e.ID)
			return nil
		})
		c := &Consumer{processor: *p}

		if processed := c.processFetches(context.Background(), buildFetches(first, second)); len(processed) != 2 {
			t.Fatalf("processed = %d", len(processed))
		}
		if len(producer.records) != 0 || len(applied) != 2 || applied[0].String() != readHeader(first, "ce_id") {
			t.Fatalf("applied %v, %d dead letters", applied, len(producer.records))
		}
		if tries < 1000 || tries > 24*60*60 {
			t.Errorf("tries = %d", tries)
		}
		if after := readGroupCounter(t, "kumi.events.waiting", group); duringOutage != 1 || after != 0 {
			t.Errorf("waiting = %d during the outage, %d after", duringOutage, after)
		}
		if got := readGroupCounter(t, "kumi.events.failures", group); got != 0 {
			t.Errorf("failures = %d", got)
		}
	})
}

func TestAnErrorNobodyKnowsStaysBoundedAndTheNextEventIsApplied(t *testing.T) {
	installMetricReader()
	bad, good := buildRecord(t, tenantID), buildRecord(t, tenantID)
	synctest.Test(t, func(t *testing.T) {
		const group = "patient-unknown"
		producer, tries, applied := &fakeProducer{}, 0, 0
		p := buildPatientProcessor(t, group, producer, func(_ context.Context, e cloudevent.Event) error {
			if e.ID.String() != readHeader(bad, "ce_id") {
				applied++
				return nil
			}
			if tries++; tries == 1 {
				return errDatabaseDown
			}
			return errors.New("nobody knows")
		})
		c := &Consumer{processor: *p}

		if processed := c.processFetches(context.Background(), buildFetches(bad, good)); len(processed) != 2 {
			t.Fatalf("processed = %d", len(processed))
		}
		if len(producer.records) != 1 || readHeader(producer.records[0], HeaderDeadLetterAttempts) != "3" || tries != 4 || applied != 1 {
			t.Fatalf("%d dead letters after %d tries, %d applied", len(producer.records), tries, applied)
		}
		if got := readGroupCounter(t, "kumi.events.failures", group); got != 3 {
			t.Errorf("failures = %d", got)
		}
	})
}

func TestShutdownWhileTheDatabaseIsDownCommitsNothing(t *testing.T) {
	record := buildRecord(t, tenantID)
	synctest.Test(t, func(t *testing.T) {
		producer := &fakeProducer{}
		p := buildPatientProcessor(t, "patient-shutdown", producer, func(context.Context, cloudevent.Event) error { return errDatabaseDown })
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(time.Hour, cancel)
		started := time.Now()

		processed := (&Consumer{processor: *p}).processFetches(ctx, buildFetches(record))

		if len(processed) != 0 || len(producer.records) != 0 || time.Since(started) != time.Hour {
			t.Fatalf("processed %d, %d dead letters, stopped after %s", len(processed), len(producer.records), time.Since(started))
		}
	})
}
