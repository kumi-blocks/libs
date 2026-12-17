//go:build integration

package ratelimit

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/testcontainers/testcontainers-go"
	tcvalkey "github.com/testcontainers/testcontainers-go/modules/valkey"
	"github.com/valkey-io/valkey-go"
)

const valkeyImage = "valkey/valkey:8.1-alpine"

func startValkey(t *testing.T) (*tcvalkey.ValkeyContainer, string) {
	t.Helper()
	ctx := context.Background()
	container, err := tcvalkey.Run(ctx, valkeyImage)
	t.Cleanup(func() {
		if terr := testcontainers.TerminateContainer(container); terr != nil {
			t.Errorf("terminate valkey: %v", terr)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	uri, err := container.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return container, strings.TrimPrefix(uri, "redis://")
}

func newValkeyLimiter(t *testing.T, addr string) *ValkeyLimiter {
	t.Helper()
	l, err := NewValkeyLimiter(ValkeyConfig{Addresses: []string{addr}, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)
	return l
}

func TestValkeyLimiterIsExactAcrossReplicas(t *testing.T) {
	_, addr := startValkey(t)
	replicas := []IRateLimiter{newValkeyLimiter(t, addr), newValkeyLimiter(t, addr), newValkeyLimiter(t, addr)}
	key, policy := newKey(), Policy{RequestsPerSecond: 1, Burst: 6}

	allowed := 0
	for i := range 12 {
		d, err := replicas[i%len(replicas)].Allow(context.Background(), key, policy)
		if err != nil {
			t.Fatal(err)
		}
		if d.Allowed {
			allowed++
		}
	}

	if allowed != 6 {
		t.Fatalf("allowed %d across 3 replicas, want exactly the burst of 6", allowed)
	}
}

func TestValkeyLimiterReportsRetryAfterAndRefills(t *testing.T) {
	_, addr := startValkey(t)
	l := newValkeyLimiter(t, addr)
	key, policy := newKey(), Policy{RequestsPerSecond: 10, Burst: 10}

	if got := countAllowed(t, l, key, policy, 10); got != 10 {
		t.Fatalf("allowed %d, want 10", got)
	}
	denied, err := l.Allow(context.Background(), key, policy)
	if err != nil || denied.Allowed || denied.RetryAfter <= 0 || denied.RetryAfter > 100*time.Millisecond {
		t.Fatalf("denied = %+v, err %v", denied, err)
	}

	time.Sleep(denied.RetryAfter + 10*time.Millisecond)
	after, err := l.Allow(context.Background(), key, policy)
	if err != nil || !after.Allowed {
		t.Fatalf("after retry = %+v, err %v", after, err)
	}
}

func TestValkeyLimiterStoresOneExpiringKeyPerTenantAndProduct(t *testing.T) {
	_, addr := startValkey(t)
	l := newValkeyLimiter(t, addr)
	key := Key{TenantID: ids.NewV7(), Product: "ledger"}

	if _, err := l.Allow(context.Background(), key, Policy{RequestsPerSecond: 5}); err != nil {
		t.Fatal(err)
	}

	client, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{addr}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ttl, err := client.Do(context.Background(), client.B().Pttl().Key("kumi:ratelimit:{"+key.TenantID.String()+"}:ledger").Build()).AsInt64()
	if err != nil || ttl <= 0 || ttl > 1000 {
		t.Fatalf("pttl = %d, err %v", ttl, err)
	}
}

func TestValkeyFailureLetsRequestsThrough(t *testing.T) {
	container, addr := startValkey(t)
	l := newValkeyLimiter(t, addr)
	key, policy := newKey(), Policy{RequestsPerSecond: 1, Burst: 1}
	if got := countAllowed(t, l, key, policy, 1); got != 1 {
		t.Fatalf("allowed %d before the failure", got)
	}

	if err := container.Stop(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Allow(context.Background(), key, policy); !errors.Is(err, ErrValkeyUnavailable) {
		t.Fatalf("err = %v, want ErrValkeyUnavailable", err)
	}

	logs := &bytes.Buffer{}
	tenant := tenancy.Tenant{ID: ids.NewV7()}
	rec := serve(t, newHandler(NewDenialWindow(l, 10, nil), NewStaticPolicy(policy), logs), &tenant)
	if rec.Code != http.StatusNoContent || !strings.Contains(logs.String(), "rate limiter unavailable") {
		t.Fatalf("status %d, logs %q", rec.Code, logs)
	}
}

func TestValkeyLimiterConnectsLazily(t *testing.T) {
	l := newValkeyLimiter(t, "127.0.0.1:1")

	_, first := l.Allow(context.Background(), newKey(), Policy{RequestsPerSecond: 1})
	_, second := l.Allow(context.Background(), newKey(), Policy{RequestsPerSecond: 1})

	if !errors.Is(first, ErrValkeyUnavailable) || !errors.Is(second, ErrValkeyUnavailable) || !strings.Contains(second.Error(), "waiting to reconnect") {
		t.Fatalf("first %v, second %v", first, second)
	}
}
