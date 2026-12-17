package ratelimit

import (
	"strings"
	"testing"
)

func TestConfigValidateReportsEveryProblem(t *testing.T) {
	err := Config{Backend: BackendValkey, DefaultRPS: -1}.Validate()

	for _, want := range []string{"RATELIMIT_PRODUCT", "RATELIMIT_DEFAULT_RPS", "RATELIMIT_VALKEY_ADDRS"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %s", err, want)
		}
	}
}

func TestBackendUnmarshalTextRejectsUnknown(t *testing.T) {
	var b Backend
	if err := b.UnmarshalText([]byte("redis")); err == nil {
		t.Fatal("redis accepted")
	}
	if err := b.UnmarshalText([]byte("valkey")); err != nil || b != BackendValkey {
		t.Fatalf("backend = %q, err %v", b, err)
	}
}

func TestNewLimiterFromConfigPicksTheBackend(t *testing.T) {
	memory, closeMemory, err := NewLimiterFromConfig(Config{Backend: BackendMemory, Product: "ledger"})
	if err != nil {
		t.Fatal(err)
	}
	closeMemory()
	if _, ok := memory.(*MemoryLimiter); !ok {
		t.Fatalf("memory backend = %T", memory)
	}

	valkey, closeValkey, err := NewLimiterFromConfig(Config{Backend: BackendValkey, Product: "ledger", ValkeyAddrs: []string{"127.0.0.1:1"}, ValkeyTLS: true})
	if err != nil {
		t.Fatal(err)
	}
	defer closeValkey()
	if _, ok := valkey.(*DenialWindow); !ok {
		t.Fatalf("valkey backend = %T", valkey)
	}

	if _, _, err := NewLimiterFromConfig(Config{Backend: "redis", Product: "ledger"}); err == nil {
		t.Fatal("unknown backend accepted")
	}
}

func TestDefaultPolicyComesFromConfig(t *testing.T) {
	p := Config{DefaultPlan: "byoc", DefaultRPS: 50, DefaultBurst: 100}.DefaultPolicy()

	if p != (Policy{Plan: "byoc", RequestsPerSecond: 50, Burst: 100}) {
		t.Fatalf("policy = %+v", p)
	}
}
