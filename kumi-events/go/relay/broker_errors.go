package relay

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"

	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
)

// ErrBrokerUnavailable is what RelayPending returns when messages wait for the broker: they spent no attempt.
var ErrBrokerUnavailable = errors.New("relay: broker unavailable")

var (
	// refusals are about one message or one topic, though Kafka calls some of them retriable: they spend attempts, so a
	// topic that does not exist does not hold its messages for ever.
	refusals = []error{
		kerr.CorruptMessage, kerr.UnknownTopicOrPartition, kerr.UnknownTopicID, kerr.InconsistentTopicID,
		kerr.InvalidTopicException, kerr.TopicAuthorizationFailed, kerr.MessageTooLarge, kerr.RecordListTooLarge,
	}
	unavailabilities = []error{
		context.DeadlineExceeded, context.Canceled, io.EOF, io.ErrUnexpectedEOF, net.ErrClosed,
		kgo.ErrRecordTimeout, kgo.ErrRecordRetries, kgo.ErrMaxBuffered, kgo.ErrClientClosed, kerr.SaslAuthenticationFailed,
	}
)

// IsPassing reports a failure to publish that is about the broker and not about the message, such as a broker that does
// not answer, a partition without a leader, too few replicas or throttling. An error it does not know is not passing.
func IsPassing(err error) bool {
	is := func(target error) bool { return errors.Is(err, target) }
	if err == nil || slices.ContainsFunc(refusals, is) {
		return false
	}
	if _, ok := errors.AsType[net.Error](err); ok {
		return true
	}
	return slices.ContainsFunc(unavailabilities, is) || kerr.IsRetriable(err) || kgo.IsRetryableBrokerErr(err)
}
