package license

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"slices"
	"time"
)

const DefaultWarnDays = 30

var registryHashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// License is the claims of a license. DeploymentID is only a label. RegistrySHA256 ties the license to the tenants file
// issued with it, and is empty in the license of our own SaaS (ADR 39 sections 1 and 2).
type License struct {
	// KeyID is the key that signed the license, set by Verifier.Verify. It is in the header, not in the claims.
	KeyID            string           `json:"-"`
	ID               string           `json:"license_id"`
	Customer         string           `json:"customer"`
	DeploymentID     string           `json:"deployment_id"`
	Products         []string         `json:"products"`
	RegistrySHA256   string           `json:"registry_sha256,omitempty"`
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
	if l.RegistrySHA256 != "" && !registryHashPattern.MatchString(l.RegistrySHA256) {
		problems = append(problems, errors.New("registry_sha256 must be 64 lowercase hex digits"))
	}
	if l.NotBefore.IsZero() || l.ExpiresAt.IsZero() || !l.ExpiresAt.After(l.NotBefore) {
		problems = append(problems, errors.New("expires_at must be after not_before"))
	}
	if l.WarnDays < 0 {
		problems = append(problems, errors.New("warn_days must not be negative"))
	}
	return errors.Join(problems...)
}

// HashRegistry is the registry_sha256 of a tenants file: the hash of its bytes as they are on disk.
func HashRegistry(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (l License) Covers(product string) bool { return slices.Contains(l.Products, product) }

func (l License) readWarnPeriod() time.Duration {
	days := l.WarnDays
	if days == 0 {
		days = DefaultWarnDays
	}
	return time.Duration(days) * 24 * time.Hour
}
