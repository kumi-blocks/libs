package config

import (
	"log/slog"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-runtime/go/runmode"
)

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load[Base]()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RunMode != runmode.All || cfg.HTTPAddr != ":8080" || cfg.AdminAddr != ":8081" || cfg.ShutdownTimeout != 25*time.Second || cfg.LogLevel != slog.LevelInfo {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadFromEnv(t *testing.T) {
	t.Setenv("RUN_MODE", "worker")
	t.Setenv("LOG_LEVEL", "debug")
	t.Setenv("SHUTDOWN_TIMEOUT", "5s")
	cfg, err := Load[Base]()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RunMode != runmode.Worker || cfg.LogLevel != slog.LevelDebug || cfg.ShutdownTimeout != 5*time.Second {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestLoadRejectsInvalidRunMode(t *testing.T) {
	t.Setenv("RUN_MODE", "query")
	if _, err := Load[Base](); err == nil {
		t.Fatal("expected error for invalid RUN_MODE")
	}
}
