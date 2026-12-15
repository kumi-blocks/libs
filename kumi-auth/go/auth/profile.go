package auth

import (
	"fmt"

	"github.com/go-jose/go-jose/v4"
)

type Profile string

const (
	ProfileKumi     Profile = "kumi"
	ProfileExternal Profile = "external"
)

const (
	DefaultTenantClaim = "tid"
	DefaultScopeClaim  = "scope"
	minRSAKeyBits      = 2048
)

var ExternalAlgorithms = []jose.SignatureAlgorithm{jose.RS256, jose.PS256, jose.ES256, jose.ES384, jose.EdDSA}

func ParseProfile(s string) (Profile, error) {
	switch p := Profile(s); p {
	case ProfileKumi, ProfileExternal:
		return p, nil
	case "":
		return ProfileKumi, nil
	default:
		return "", fmt.Errorf("auth: invalid AUTH_PROFILE %q, expected kumi or external", s)
	}
}

func (p *Profile) UnmarshalText(b []byte) error {
	parsed, err := ParseProfile(string(b))
	if err != nil {
		return err
	}
	*p = parsed
	return nil
}
