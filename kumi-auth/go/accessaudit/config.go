package accessaudit

import (
	"errors"
	"fmt"
	"log/slog"
)

// Mode is where the read policy comes from: the per-tenant settings Kiroku publishes, or one policy for all.
type Mode string

const (
	ModeKiroku    Mode = "kiroku"
	ModeOff       Mode = "off"
	ModeSensitive Mode = "sensitive"
	ModeAll       Mode = "all"
)

func (m *Mode) UnmarshalText(b []byte) error {
	switch mode := Mode(b); mode {
	case ModeKiroku, ModeOff, ModeSensitive, ModeAll:
		*m = mode
		return nil
	default:
		return fmt.Errorf("accessaudit: invalid AUDIT_ACCESS_READS %q, expected kiroku, off, sensitive or all", b)
	}
}

type Config struct {
	AccessReads   Mode       `env:"AUDIT_ACCESS_READS" envDefault:"off"`
	SettingsTopic string     `env:"AUDIT_SETTINGS_TOPIC" envDefault:"kiroku.settings.v1"`
	DefaultReads  ReadPolicy `env:"AUDIT_DEFAULT_READS" envDefault:"sensitive"`
}

// NewSource builds the read policy source. With kiroku it is the settings watcher, which the product adds to its
// app and to its readiness; otherwise the watcher is nil.
func NewSource(cfg Config, brokers []string, logger *slog.Logger) (PolicySource, *Watcher, error) {
	switch cfg.AccessReads {
	case ModeOff, "":
		return StaticSource{Policy: ReadsNone}, nil, nil
	case ModeSensitive:
		return StaticSource{Policy: ReadsSensitive}, nil, nil
	case ModeAll:
		return StaticSource{Policy: ReadsAll}, nil, nil
	case ModeKiroku:
		if len(brokers) == 0 {
			return nil, nil, errors.New("accessaudit: AUDIT_ACCESS_READS=kiroku needs the Kafka brokers")
		}
		w, err := NewWatcher(WatcherConfig{Brokers: brokers, Topic: cfg.SettingsTopic, DefaultReads: cfg.DefaultReads, Logger: logger})
		if err != nil {
			return nil, nil, err
		}
		return w, w, nil
	default:
		return nil, nil, fmt.Errorf("accessaudit: invalid AUDIT_ACCESS_READS %q", cfg.AccessReads)
	}
}
