package auth_test

import (
	"context"
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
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

func TestMFAPolicyClaimIsExposed(t *testing.T) {
	issuer := authtest.Default()
	verifier := issuer.NewVerifier()
	tid := ids.NewV7()

	cases := []struct {
		name     string
		policy   string
		optional bool
	}{
		{"optional", auth.MFAOptional, true},
		{"required", auth.MFARequired, false},
		{"absent", "", false},
		{"unknown", "off", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			claims, err := verifier.Verify(context.Background(), issuer.SignToken(authtest.Token{TenantID: tid, AuthMethods: []string{"pwd"}, MFAPolicy: tc.policy}))
			if err != nil {
				t.Fatal(err)
			}
			if claims.MFAPolicy != tc.policy || claims.IsMFAOptional() != tc.optional {
				t.Fatalf("claims = %+v, want policy %q optional %v", claims, tc.policy, tc.optional)
			}
		})
	}
}
