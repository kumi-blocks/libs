package auth

import (
	"context"
	"fmt"
	"slices"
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

// contractMarks are all the marks a contract may declare (ADR 32, ADR 40). A mark outside it stops the startup, so a
// misspelled one never leaves a scope open.
var contractMarks = []string{MarkStepUp, MarkFreshMFA, "money", "platform_only", "separated"}

type scopeBlock struct {
	Scopes []struct {
		Name  Permission `yaml:"name"`
		Marks []string   `yaml:"marks"`
	} `yaml:"scopes"`
}

// readMarkedScopes answers the scopes of the block under each mark.
func (b scopeBlock) readMarkedScopes() (map[string]map[Permission]bool, error) {
	marked := map[string]map[Permission]bool{}
	for _, scope := range b.Scopes {
		for _, mark := range scope.Marks {
			if !slices.Contains(contractMarks, mark) {
				return nil, fmt.Errorf("scope %s has the unknown mark %q in x-kumi-scopes", scope.Name, mark)
			}
			if marked[mark] == nil {
				marked[mark] = map[Permission]bool{}
			}
			marked[mark][scope.Name] = true
		}
	}
	return marked, nil
}

func requireStepUp(ctx context.Context, claims Claims, p Permission) error {
	if claims.passesStepUp() {
		return nil
	}
	return challengePerson(ctx, fmt.Sprintf("scope %s requires multi-factor authentication", p))
}

func requireFreshMFA(ctx context.Context, claims Claims, p Permission) error {
	if !claims.isPerson() {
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
