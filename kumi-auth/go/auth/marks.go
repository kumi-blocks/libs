package auth

import (
	"context"
	"fmt"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

// The marks of the x-kumi-scopes block of a contract that the route policy enforces (ADR 40).
const (
	// MarkStepUp asks a person's token for MFA, unless the tenant made it optional. An app's token passes.
	MarkStepUp = "step_up"
	// MarkFreshMFA asks for a person's token with MFA at most FreshMFAMaxAge old, in every tenant. An app's token is refused.
	MarkFreshMFA = "fresh_mfa"
)

// FreshMFAMaxAge is how old the auth_time of a token may be on a MarkFreshMFA scope, and the max_age of the challenge.
const FreshMFAMaxAge = 10 * time.Minute

// The marks that need nothing from the enforcement of ADR 40: money asks for a DPoP-bound token and MFA (ADR 16),
// platform_only is the mark callers replaces (ADR 42), and separated stays out of the system profiles.
const (
	markMoney        = "money"
	markPlatformOnly = "platform_only"
	markSeparated    = "separated"
)

// contractMarks are all the marks a contract may declare (ADR 32, ADR 40). A mark outside it stops the startup, so a
// misspelled one never leaves a scope open.
var contractMarks = []string{MarkStepUp, MarkFreshMFA, markMoney, markPlatformOnly, markSeparated}

func requireStepUp(ctx context.Context, claims Claims, isPerson bool, p Permission) error {
	if claims.passesStepUp(isPerson) {
		return nil
	}
	return challengePerson(ctx, fmt.Sprintf("scope %s requires multi-factor authentication", p))
}

func requireFreshMFA(ctx context.Context, claims Claims, isPerson bool, p Permission) error {
	if !isPerson {
		return errs.Newf(errs.InsufficientScope, "scope %s takes only a person's token with recent multi-factor authentication", p)
	}
	if claims.HasFreshMFA() {
		return nil
	}
	return challengePerson(ctx, fmt.Sprintf("scope %s requires multi-factor authentication in the last %d minutes", p, int(FreshMFAMaxAge.Minutes())))
}

func challengePerson(ctx context.Context, detail string) error {
	scheme := challengeBearer
	if ReadProvenKey(ctx) != "" {
		scheme = challengeDPoP
	}
	return errs.Wrap(errs.Unauthenticated, &challenge{scheme: scheme, code: codeInsufficientAuthentication, maxAge: FreshMFAMaxAge}, detail)
}
