package ratelimit

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/valkey-io/valkey-go"
)

const (
	DefaultValkeyTimeout = 50 * time.Millisecond
	reconnectWait        = time.Second
	keyPrefix            = "kumi:ratelimit:"
)

var ErrValkeyUnavailable = errors.New("ratelimit: valkey unavailable")

var gcraScript = valkey.NewLuaScript(`
local rate = tonumber(ARGV[1])
local burst = tonumber(ARGV[2])
local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000000 + tonumber(clock[2])
local interval = 1000000 / rate
local tolerance = interval * burst
local tat = tonumber(redis.call('GET', KEYS[1]) or now)
if tat < now then tat = now end
local next_tat = tat + interval
local allow_at = next_tat - tolerance
if now < allow_at then
  return {0, 0, math.ceil(allow_at - now), math.ceil(tat - now)}
end
redis.call('SET', KEYS[1], string.format('%.0f', next_tat), 'PX', math.ceil((next_tat - now) / 1000) + 1)
return {1, math.floor((tolerance - (next_tat - now)) / interval), 0, math.ceil(next_tat - now)}
`)

var _ IRateLimiter = (*ValkeyLimiter)(nil)

type ValkeyConfig struct {
	Addresses []string
	Username  string
	Password  string
	TLS       *tls.Config
	Timeout   time.Duration
}

type ValkeyLimiter struct {
	cfg ValkeyConfig

	mu          sync.Mutex
	client      valkey.Client
	lastAttempt time.Time
}

func NewValkeyLimiter(cfg ValkeyConfig) (*ValkeyLimiter, error) {
	if len(cfg.Addresses) == 0 {
		return nil, errors.New("ratelimit: valkey needs at least one address")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultValkeyTimeout
	}
	return &ValkeyLimiter{cfg: cfg}, nil
}

func (l *ValkeyLimiter) Allow(ctx context.Context, key Key, policy Policy) (Decision, error) {
	if !policy.IsLimited() {
		return Decision{Allowed: true}, nil
	}
	client, err := l.connect()
	if err != nil {
		return Decision{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, l.cfg.Timeout)
	defer cancel()
	values, err := gcraScript.Exec(ctx, client, []string{buildValkeyKey(key)}, []string{
		fmt.Sprint(policy.RequestsPerSecond), fmt.Sprint(policy.readBurst()),
	}).AsIntSlice()
	if err != nil {
		return Decision{}, fmt.Errorf("%w: %s: %w", ErrValkeyUnavailable, key, err)
	}
	if len(values) != 4 {
		return Decision{}, fmt.Errorf("%w: %s: unexpected reply %v", ErrValkeyUnavailable, key, values)
	}
	return Decision{
		Allowed:    values[0] == 1,
		Remaining:  max(values[1], 0),
		RetryAfter: time.Duration(values[2]) * time.Microsecond,
		ResetAfter: time.Duration(values[3]) * time.Microsecond,
	}, nil
}

func (l *ValkeyLimiter) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.client != nil {
		l.client.Close()
		l.client = nil
	}
}

func (l *ValkeyLimiter) connect() (valkey.Client, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.client != nil {
		return l.client, nil
	}
	if time.Since(l.lastAttempt) < reconnectWait {
		return nil, fmt.Errorf("%w: waiting to reconnect", ErrValkeyUnavailable)
	}
	l.lastAttempt = time.Now()
	client, err := valkey.NewClient(valkey.ClientOption{
		InitAddress:      l.cfg.Addresses,
		Username:         l.cfg.Username,
		Password:         l.cfg.Password,
		TLSConfig:        l.cfg.TLS,
		Dialer:           net.Dialer{Timeout: l.cfg.Timeout * 4},
		ConnWriteTimeout: l.cfg.Timeout * 4,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrValkeyUnavailable, err)
	}
	l.client = client
	return client, nil
}

func buildValkeyKey(key Key) string {
	return keyPrefix + "{" + key.TenantID.String() + "}:" + key.readBucket()
}
