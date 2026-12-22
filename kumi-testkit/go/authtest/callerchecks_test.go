package authtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const callerCode = `package app

import "slices"

func (c Claims) isPerson() bool      { return c.AuthMethods != nil }
func hasMFA(amr []string) bool       { return slices.Contains(amr, "mfa") }
func isApp(c Claims) bool            { return c.Subject == c.ClientID }
func isKanri(c Claims, a App) bool   { return a.ClientID() == c.ClientID }
func isOperator(c Claims, s S) bool  { return c.TenantID == s.PlatformTenantID }
func isPlatform(id string, s S) bool { return id != s.platform }

func validate(c Config) bool       { return c.ClientID == "" || c.PlatformTenantID == "" }
func isSaaS(t Tenant) bool         { return t.Kind == KindPlatform }
func isSameTenant(a, b Claims) bool { return a.TenantID == b.TenantID }
func hasScope(c Claims) bool       { return slices.Contains(c.Scopes, "x") }
`

func TestFindCallerChecksNamesOnlyTheChecksOfWhoCalls(t *testing.T) {
	root := t.TempDir()
	for path, code := range map[string]string{"app/caller.go": callerCode, "app/caller_test.go": callerCode, "vendor/x/caller.go": callerCode, "app/README.md": "amr == nil"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(path)), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, path), []byte(code), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	found, err := FindCallerChecks(root,
		CallerCheckException{File: "app/caller.go", Function: "isPlatform", Reason: "the platform tenant has no row to resolve"},
		CallerCheckException{File: "app/caller.go", Function: "isKanri"},
		CallerCheckException{File: "app/caller.go", Function: "removed", Reason: "gone"},
	)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"app/caller.go:5: isPerson compares amr", "app/caller.go:6: hasMFA looks into amr", "app/caller.go:7: isApp compares the client_id",
		"app/caller.go:9: isOperator compares the platform tenant", "app/caller.go: the exception of isKanri needs a reason",
		"app/caller.go: the exception of removed has nothing to except",
	}
	if len(found) != len(want) {
		t.Fatalf("found:\n%s", strings.Join(found, "\n"))
	}
	for i, prefix := range want {
		if !strings.HasPrefix(found[i], prefix) {
			t.Errorf("found %q, want %q", found[i], prefix)
		}
	}
	if _, err = FindCallerChecks(filepath.Join(root, "missing")); err == nil {
		t.Error("a missing root passed")
	}
}
