package auth

import "testing"

func TestParseKeyIDTenant(t *testing.T) {
	if got := BuildKeyID(testTenant, 3); got != "01990000-0000-7000-8000-00000000000a-v3" {
		t.Fatalf("kid = %s", got)
	}
	if tenant, ok := ParseKeyIDTenant(testKeyID(12)); !ok || tenant != testTenant {
		t.Fatalf("tenant = %s, %v", tenant, ok)
	}
	for _, kid := range []string{
		"",
		"-v1",
		"authtest",
		testTenant.String(),
		testTenant.String() + "-v",
		testTenant.String() + "-v0",
		testTenant.String() + "-v01",
		testTenant.String() + "-v-1",
		testTenant.String() + "-vx",
		"01990000-0000-7000-8000-00000000000A-v1",
		"00000000-0000-0000-0000-000000000000-v1",
		"acme-v1",
	} {
		if _, ok := ParseKeyIDTenant(kid); ok {
			t.Errorf("kid %q must not parse", kid)
		}
	}
}
