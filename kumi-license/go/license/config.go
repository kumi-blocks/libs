package license

import (
	"errors"
	"time"
)

type Config struct {
	File         string        `env:"LICENSE_FILE" envDefault:"/etc/kumi/license/license.jwt"`
	Product      string        `env:"LICENSE_PRODUCT"`
	DeploymentID string        `env:"LICENSE_DEPLOYMENT_ID"`
	CheckEvery   time.Duration `env:"LICENSE_CHECK_EVERY" envDefault:"1h"`
}

func (c Config) Validate() error {
	var problems []error
	if c.File == "" {
		problems = append(problems, errors.New("LICENSE_FILE is required"))
	}
	if c.Product == "" {
		problems = append(problems, errors.New("LICENSE_PRODUCT is required"))
	}
	if c.CheckEvery <= 0 {
		problems = append(problems, errors.New("LICENSE_CHECK_EVERY must be positive"))
	}
	return errors.Join(problems...)
}
