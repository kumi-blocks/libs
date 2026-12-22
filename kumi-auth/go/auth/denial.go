package auth

import (
	"context"
	"errors"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const instrumentationName = "github.com/kumi-blocks/libs/kumi-auth/go/auth"

// DenialReason is which rule of the route refused a verified token (ADR 42).
type DenialReason string

const (
	// DeniedCaller is a kind of caller the scope does not take.
	DeniedCaller DenialReason = "caller"
	// DeniedScope is a token without the scope, or a route the policy does not know.
	DeniedScope DenialReason = "scope"
	// DeniedSecondFactor is a mark of the scope the token does not satisfy: money, step_up or fresh_mfa.
	DeniedSecondFactor DenialReason = "second_factor"
)

type denial struct {
	err    error
	reason DenialReason
}

func (d *denial) Error() string { return d.err.Error() }

func (d *denial) Unwrap() error { return d.err }

// ReadDenialReason answers why RoutePolicy.Authorize refused, empty for any other error.
func ReadDenialReason(err error) DenialReason {
	var d *denial
	if errors.As(err, &d) {
		return d.reason
	}
	return ""
}

var loadDenialCounter = sync.OnceValue(func() metric.Int64Counter {
	counter, _ := otel.Meter(instrumentationName).Int64Counter("kumi.auth.denials",
		metric.WithDescription("verified tokens a route refused, by the rule that refused them and the kind of caller"))
	return counter
})

func deny(ctx context.Context, claims Claims, reason DenialReason, err error) error {
	if counter := loadDenialCounter(); counter != nil {
		counter.Add(ctx, 1, metric.WithAttributes(
			attribute.String("kumi.denial.reason", string(reason)), attribute.String("kumi.caller", claims.Caller.readKind())))
	}
	return &denial{err: err, reason: reason}
}
