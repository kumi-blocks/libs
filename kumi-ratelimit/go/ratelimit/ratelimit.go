package ratelimit

import (
	"context"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

type Key struct {
	TenantID ids.UUID
	Product  string
	// Service is the service of Kumi that calls for the tenant, which has a bucket of its own. Empty is everybody else.
	Service string
}

func (k Key) String() string { return k.TenantID.String() + ":" + k.readBucket() }

func (k Key) readBucket() string {
	if k.Service == "" {
		return k.Product
	}
	return k.Product + ":service:" + k.Service
}

type Policy struct {
	Plan              string
	RequestsPerSecond int64
	Burst             int64
}

func (p Policy) IsLimited() bool { return p.RequestsPerSecond > 0 }

// scale answers the policy with times the rate and the burst.
func (p Policy) scale(times int64) Policy {
	p.RequestsPerSecond = min(p.RequestsPerSecond, maxRequestsPerSecond/times) * times
	p.Burst = min(p.Burst, maxRequestsPerSecond/times) * times
	return p
}

func (p Policy) readBurst() int64 { return max(p.Burst, p.RequestsPerSecond, 1) }

type Decision struct {
	Allowed    bool
	Remaining  int64
	RetryAfter time.Duration
	ResetAfter time.Duration
}

type IRateLimiter interface {
	Allow(ctx context.Context, key Key, policy Policy) (Decision, error)
}
