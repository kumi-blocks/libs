package auth

import (
	"net/http"
	"strings"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

// VerifyRequest checks the token of an HTTP request and, when the token is bound to a DPoP key (cnf.jkt), the proof
// of that request. It answers the claims and the thumbprint of the proven key, empty for a bearer token.
func (v *Verifier) VerifyRequest(r *http.Request, proofs *ProofVerifier) (Claims, string, error) {
	scheme, raw, err := readAuthorization(r.Header.Get("Authorization"))
	if err != nil {
		return Claims{}, "", err
	}
	claims, jkt, err := v.verifyToken(r.Context(), raw)
	if err != nil {
		return Claims{}, "", err
	}
	switch {
	case jkt == "" && scheme == challengeDPoP:
		return Claims{}, "", refuseToken(challengeDPoP, "the DPoP scheme needs a DPoP-bound token")
	case jkt == "":
		return claims, "", nil
	case scheme != challengeDPoP:
		return Claims{}, "", refuseToken(challengeDPoP, "a DPoP-bound token must use the DPoP scheme")
	case proofs == nil:
		return Claims{}, "", errs.New(errs.Internal, "no DPoP proof verifier is configured")
	}
	if err = proofs.Check(r, raw, jkt); err != nil {
		return Claims{}, "", err
	}
	return claims, jkt, nil
}

func readAuthorization(header string) (string, string, error) {
	scheme, token, ok := strings.Cut(header, " ")
	token = strings.TrimSpace(token)
	if !ok || token == "" {
		return "", "", errs.New(errs.Unauthenticated, "bearer token is required")
	}
	switch {
	case strings.EqualFold(scheme, challengeBearer):
		return challengeBearer, token, nil
	case strings.EqualFold(scheme, challengeDPoP):
		return challengeDPoP, token, nil
	default:
		return "", "", errs.New(errs.Unauthenticated, "bearer token is required")
	}
}
