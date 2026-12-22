package relay_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/libs/kumi-events/go/relay"
)

func TestOnlyAFailureOfTheBrokerIsPassing(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"record timeout":            {kgo.ErrRecordTimeout, true},
		"deadline":                  {context.DeadlineExceeded, true},
		"connection refused":        {&net.OpError{Op: "dial", Err: errors.New("refused")}, true},
		"connection closed":         {io.ErrUnexpectedEOF, true},
		"producer closed":           {kgo.ErrClientClosed, true},
		"no leader":                 {kerr.LeaderNotAvailable, true},
		"leader moved":              {kerr.NotLeaderForPartition, true},
		"too few replicas":          {kerr.NotEnoughReplicas, true},
		"throttling":                {kerr.ThrottlingQuotaExceeded, true},
		"credentials refused":       {kerr.SaslAuthenticationFailed, true},
		"timeout without a leader":  {fmt.Errorf("%w, last err: %w", kgo.ErrRecordTimeout, kerr.LeaderNotAvailable), true},
		"timeout without the topic": {fmt.Errorf("%w, last err: %w", kgo.ErrRecordTimeout, kerr.UnknownTopicOrPartition), false},
		"no topic":                  {kerr.UnknownTopicOrPartition, false},
		"topic refuses":             {kerr.TopicAuthorizationFailed, false},
		"too large":                 {kerr.MessageTooLarge, false},
		"corrupt":                   {kerr.CorruptMessage, false},
		"invalid record":            {kerr.InvalidRecord, false},
		"unknown":                   {errors.New("something else"), false},
		"none":                      {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.err
			if err != nil {
				err = fmt.Errorf("publish: %w", err)
			}
			if got := relay.IsPassing(err); got != tc.want {
				t.Fatalf("passing = %v", got)
			}
		})
	}
}

// outage relays an outbox in memory once per second of a clock that it moves.
type outage struct {
	t        *testing.T
	source   *memorySource
	producer *fakeProducer
	relay    *relay.Relay
	now      time.Time
}

func newOutage(t *testing.T, batchSize int, messages ...outbox.Message) *outage {
	t.Helper()
	o := &outage{t: t, source: &memorySource{messages: messages}, producer: &fakeProducer{}, now: time.Now()}
	r, err := relay.New(o.source, o.producer, relay.Config{
		Source: "/kura", BatchSize: batchSize, MaxAttempts: 3, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return o.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	o.relay = r
	return o
}

func (o *outage) tick(times int) (failed error) {
	for range times {
		if err := o.relay.RelayPending(context.Background()); err != nil {
			failed = err
		}
		o.now = o.now.Add(time.Second)
	}
	return failed
}

func (o *outage) assertNoAttemptSpent() {
	o.t.Helper()
	for _, m := range o.source.messages {
		if m.Attempts != 0 {
			o.t.Fatalf("%s spent %d attempts", m.Payload, m.Attempts)
		}
	}
}

func (o *outage) assertKeyOrder() {
	o.t.Helper()
	last := map[string]string{}
	for _, value := range o.producer.listValues() {
		key, version, _ := strings.Cut(value, "@")
		if version <= last[key] {
			o.t.Fatalf("%s was published after %s@%s", value, key, last[key])
		}
		last[key] = version
	}
}

func TestMessagesWaitForTheBrokerWithoutSpendingAttempts(t *testing.T) {
	messages := make([]outbox.Message, 0, 30)
	for key := range 15 {
		messages = append(messages, buildMessage(fmt.Sprintf("k%d", key), 1), buildMessage(fmt.Sprintf("k%d", key), 2))
	}
	o := newOutage(t, 4, messages...)
	o.producer.onProduce = func(context.Context) error { return kgo.ErrRecordTimeout }

	if err := o.tick(3600); !errors.Is(err, relay.ErrBrokerUnavailable) || !errors.Is(err, kgo.ErrRecordTimeout) {
		t.Fatalf("err = %v", err)
	}
	o.assertNoAttemptSpent()
	if o.producer.calls > 400 {
		t.Errorf("the relay tried %d times in an hour without a broker", o.producer.calls)
	}

	o.producer.onProduce = nil
	_ = o.tick(20)
	if got := countPublished(o.source.messages); got != len(messages) || len(o.producer.records) != len(messages) {
		t.Fatalf("published %d of %d in %d records", got, len(messages), len(o.producer.records))
	}
	o.assertKeyOrder()
}

func TestAPartitionWithoutALeaderHoldsOnlyItsOwnMessages(t *testing.T) {
	messages := make([]outbox.Message, 0, 82)
	for key := range 40 {
		messages = append(messages, buildMessage(fmt.Sprintf("dead%d", key), 1), buildMessage(fmt.Sprintf("dead%d", key), 2))
	}
	messages = append(messages, buildMessage("alive", 1), buildMessage("alive", 2))
	o := newOutage(t, 10, messages...)
	o.producer.refuse = func(r *kgo.Record) error {
		if strings.HasPrefix(string(r.Value), "dead") {
			return kerr.LeaderNotAvailable
		}
		return nil
	}

	_ = o.tick(300)
	if got := o.producer.listValues(); !slices.Equal(got, []string{"alive@1", "alive@2"}) {
		t.Fatalf("published = %v", got)
	}
	o.source.messages = append(o.source.messages, buildMessage("late", 1))
	_ = o.tick(1)
	if got := o.producer.listValues(); !slices.Contains(got, "late@1") {
		t.Fatalf("published = %v", got)
	}
	o.assertNoAttemptSpent()

	o.producer.refuse = nil
	_ = o.tick(30)
	if got := countPublished(o.source.messages); got != len(o.source.messages) {
		t.Fatalf("published %d of %d", got, len(o.source.messages))
	}
	o.assertKeyOrder()
}

func TestAMessageTheTopicRefusesSpendsItsAttemptsAndFreesItsKey(t *testing.T) {
	o := newOutage(t, 10, buildMessage("a", 1), buildMessage("a", 2), buildMessage("b", 1))
	o.producer.refuse = func(r *kgo.Record) error {
		if string(r.Value) == "a@1" {
			return kerr.MessageTooLarge
		}
		return nil
	}

	if err := o.tick(1); !errors.Is(err, kerr.MessageTooLarge) || errors.Is(err, relay.ErrBrokerUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if got := o.producer.listValues(); !slices.Equal(got, []string{"b@1"}) || o.source.messages[0].Attempts != 1 {
		t.Fatalf("published = %v, attempts = %d", got, o.source.messages[0].Attempts)
	}
	_ = o.tick(3)
	if got := o.producer.listValues(); !slices.Equal(got, []string{"b@1", "a@2"}) || o.source.messages[0].Attempts != 3 {
		t.Fatalf("published = %v, attempts = %d", got, o.source.messages[0].Attempts)
	}
}
