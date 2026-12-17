package config

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/kumi-blocks/libs/kumi-runtime/go/runmode"
)

type Base struct {
	RunMode         runmode.Mode  `env:"RUN_MODE" envDefault:"all"`
	HTTPAddr        string        `env:"HTTP_ADDR" envDefault:":8080"`
	AdminAddr       string        `env:"ADMIN_ADDR" envDefault:":8081"`
	Environment     string        `env:"DEPLOYMENT_ENV" envDefault:"local"`
	LogLevel        slog.Level    `env:"LOG_LEVEL" envDefault:"info"`
	ShutdownTimeout time.Duration `env:"SHUTDOWN_TIMEOUT" envDefault:"25s"`
	DrainDelay      time.Duration `env:"SHUTDOWN_DRAIN_DELAY" envDefault:"3s"`
	OTelDisabled    bool          `env:"OTEL_SDK_DISABLED" envDefault:"false"`
}

func Load[T any]() (T, error) {
	if err := ApplyProfile(); err != nil {
		var zero T
		return zero, err
	}
	cfg, err := env.ParseAs[T]()
	if err != nil {
		return cfg, fmt.Errorf("config: %w", err)
	}
	return cfg, nil
}
