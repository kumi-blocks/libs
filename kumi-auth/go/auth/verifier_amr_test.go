package auth_test

import (
	"context"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"
)

func TestAMRClaimIsExposedAndProvesMFA(t *testing.T) {
	issuer := authtest.Default()
	verifier := issuer.NewVerifier()
	tid := ids.NewV7()

	withMFA, err := verifier.Verify(context.Background(), issuer.SignToken(authtest.Token{TenantID: tid, AuthMethods: []string{"pwd", "otp", "mfa"}}))
	if err != nil {
		t.Fatal(err)
	}
	if !withMFA.HasMFA() || len(withMFA.AuthMethods) != 3 {
		t.Fatalf("claims = %+v, want amr with mfa", withMFA)
	}

	withoutMFA, err := verifier.Verify(context.Background(), issuer.SignToken(authtest.Token{TenantID: tid, AuthMethods: []string{"pwd"}}))
	if err != nil {
		t.Fatal(err)
	}
	if withoutMFA.HasMFA() {
		t.Fatal("pwd alone must not prove mfa")
	}

	app, err := verifier.Verify(context.Background(), issuer.SignToken(authtest.Token{TenantID: tid}))
	if err != nil {
		t.Fatal(err)
	}
	if app.HasMFA() || app.AuthMethods != nil {
		t.Fatalf("token without amr = %+v", app.AuthMethods)
	}
}
