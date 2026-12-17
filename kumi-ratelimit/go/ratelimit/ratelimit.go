package ratelimit

import (
	"context"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

type Key struct {
	TenantID ids.UUID
	Product  string
}

func (k Key) String() string { return k.TenantID.String() + ":" + k.Product }

type Policy struct {
	Plan              string
	RequestsPerSecond int64
	Burst             int64
}

func (p Policy) IsLimited() bool { return p.RequestsPerSecond > 0 }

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
