package license

import (
	"errors"
	"time"
)

type Config struct {
	File string `env:"LICENSE_FILE" envDefault:"/etc/kumi/license/license.jwt"`
	// Product is what the license must list. The service sets it, not the environment; empty accepts any license, which
	// always lists at least one product: an extension comes with every product (ADR 39 section 1).
	Product    string
	CheckEvery time.Duration `env:"LICENSE_CHECK_EVERY" envDefault:"1h"`
}

func (c Config) Validate() error {
	var problems []error
	if c.File == "" {
		problems = append(problems, errors.New("LICENSE_FILE is required"))
	}
	if c.CheckEvery <= 0 {
		problems = append(problems, errors.New("LICENSE_CHECK_EVERY must be positive"))
	}
	return errors.Join(problems...)
}
