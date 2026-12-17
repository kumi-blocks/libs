package license

import (
	"errors"
	"slices"
	"time"
)

const DefaultWarnDays = 30

type License struct {
	ID               string           `json:"license_id"`
	Customer         string           `json:"customer"`
	DeploymentID     string           `json:"deployment_id"`
	Products         []string         `json:"products"`
	Plugins          []string         `json:"plugins,omitempty"`
	NotBefore        time.Time        `json:"not_before"`
	ExpiresAt        time.Time        `json:"expires_at"`
	WarnDays         int              `json:"warn_days"`
	ContractedVolume map[string]int64 `json:"contracted_volume,omitempty"`
}

func (l License) Validate() error {
	var problems []error
	if l.ID == "" {
		problems = append(problems, errors.New("license_id is required"))
	}
	if l.Customer == "" {
		problems = append(problems, errors.New("customer is required"))
	}
	if l.DeploymentID == "" {
		problems = append(problems, errors.New("deployment_id is required"))
	}
	if len(l.Products) == 0 || slices.Contains(l.Products, "") {
		problems = append(problems, errors.New("products must list at least one product"))
	}
	if l.NotBefore.IsZero() || l.ExpiresAt.IsZero() || !l.ExpiresAt.After(l.NotBefore) {
		problems = append(problems, errors.New("expires_at must be after not_before"))
	}
	if l.WarnDays < 0 {
		problems = append(problems, errors.New("warn_days must not be negative"))
	}
	return errors.Join(problems...)
}

func (l License) Covers(product string) bool { return slices.Contains(l.Products, product) }

func (l License) readWarnPeriod() time.Duration {
	days := l.WarnDays
	if days == 0 {
		days = DefaultWarnDays
	}
	return time.Duration(days) * 24 * time.Hour
}
