package auth

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

// MoneyPermissions move money (ADR 16 D1, ADR 32). A route that needs one of them takes only a DPoP-bound token, and a
// token issued to a person must prove MFA in its amr claim unless the tenant made it optional. Kagi reads the same list
// to refuse issuing them unbound.
var MoneyPermissions = []Permission{
	"kura:transactions:write",
	"kura:transactions:reverse",
	"kura:holds:write",
}

func IsMoneyPermission(p Permission) bool {
	return slices.Contains(MoneyPermissions, p)
}

const (
	challengeBearer = "Bearer"
	challengeDPoP   = "DPoP"

	codeInsufficientAuthentication = "insufficient_user_authentication"
)

// challenge is the WWW-Authenticate answer of a refusal (RFC 6750, RFC 9449, RFC 9470).
type challenge struct {
	scheme string
	code   string
	maxAge time.Duration
}

func (c *challenge) Error() string { return c.code }

func (c *challenge) readHeader() string {
	header := fmt.Sprintf(`%s error="%s"`, c.scheme, c.code)
	if c.scheme == challengeDPoP {
		header += `, algs="ES256"`
	}
	if c.maxAge > 0 {
		header += fmt.Sprintf(", max_age=%d", int(c.maxAge.Seconds()))
	}
	return header
}

func refuseToken(detail string) error {
	return errs.Wrap(errs.Unauthenticated, &challenge{scheme: challengeDPoP, code: "invalid_token"}, detail)
}

type proofKey struct{}

func withProvenKey(ctx context.Context, jkt string) context.Context {
	return context.WithValue(ctx, proofKey{}, jkt)
}

// ReadProvenKey answers the thumbprint of the DPoP key the request proved, empty for a bearer token.
func ReadProvenKey(ctx context.Context) string {
	jkt, _ := ctx.Value(proofKey{}).(string)
	return jkt
}

// requireMoneyAuthentication refuses a money permission to a token the request did not prove the possession of,
// and to a person's token without MFA when the tenant requires it. A token without amr is an app's, which has no second
// factor. Only the signed kumi_mfa claim set to optional waives MFA, never the absence of amr alone.
func requireMoneyAuthentication(ctx context.Context, claims Claims, p Permission) error {
	if ReadProvenKey(ctx) == "" {
		return refuseToken(fmt.Sprintf("scope %s requires a DPoP-bound token", p))
	}
	if !claims.passesStepUp() {
		return errs.Wrap(errs.Unauthenticated, &challenge{scheme: challengeDPoP, code: codeInsufficientAuthentication},
			fmt.Sprintf("scope %s requires multi-factor authentication", p))
	}
	return nil
}
