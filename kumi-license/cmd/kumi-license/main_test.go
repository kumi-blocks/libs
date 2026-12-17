package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-license/go/license"
)

func newEnv(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := values[name]
		return v, ok
	}
}

func buildPEMKey(t *testing.T, pkcs8 bool) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blockType, marshal := "EC PRIVATE KEY", func() ([]byte, error) { return x509.MarshalECPrivateKey(key) }
	if pkcs8 {
		blockType, marshal = "PRIVATE KEY", func() ([]byte, error) { return x509.MarshalPKCS8PrivateKey(key) }
	}
	der, err := marshal()
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der}))
}

func runOK(t *testing.T, env func(string) (string, bool), args ...string) string {
	t.Helper()
	out := &bytes.Buffer{}
	if err := run(context.Background(), args, env, out); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return out.String()
}

func issueAndVerify(t *testing.T, env func(string) (string, bool), args ...string) license.License {
	t.Helper()
	dir := t.TempDir()
	trusted := filepath.Join(dir, "keys.json")
	entry := runOK(t, env, append([]string{"public-key"}, args...)...)
	if err := os.WriteFile(trusted, []byte(`{"keys":[`+strings.TrimSpace(entry)+`]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "license.jwt")
	runOK(t, env, "issue", "-customer", "acme", "-deployment-id", "acme-prod", "-products", "ledger, nagare",
		"-plugins", "pix", "-not-before", "2026-01-01T00:00:00Z", "-expires-at", "2027-01-01T00:00:00Z", "-out", file)

	var l license.License
	if err := json.Unmarshal([]byte(runOK(t, env, "verify", "-file", file, "-trusted-keys", trusted)), &l); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestIssueWithKeyFromEnv(t *testing.T) {
	for _, pkcs8 := range []bool{false, true} {
		env := newEnv(map[string]string{envSigningKey: buildPEMKey(t, pkcs8)})

		l := issueAndVerify(t, env)

		if l.Customer != "acme" || len(l.Products) != 2 || l.Products[1] != "nagare" || l.Plugins[0] != "pix" || l.ID == "" || l.WarnDays != license.DefaultWarnDays {
			t.Fatalf("license = %+v", l)
		}
	}
}

func TestIssueWithKeyFromKumiKeys(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "license-test"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "license-test", "v1.pem"), []byte(buildPEMKey(t, true)), 0o600); err != nil {
		t.Fatal(err)
	}
	env := newEnv(map[string]string{"KEYS_PROVIDER": "local", "KEYS_LOCAL_DIR": dir, envSigningRing: "license-test"})

	l := issueAndVerify(t, env, "-ensure-ring")

	if l.DeploymentID != "acme-prod" {
		t.Fatalf("license = %+v", l)
	}
}

func TestIssueToStdout(t *testing.T) {
	env := newEnv(map[string]string{envSigningKey: buildPEMKey(t, false)})

	out := runOK(t, env, "issue", "-customer", "acme", "-deployment-id", "d", "-products", "ledger", "-expires-at", "2099-01-01T00:00:00Z")

	if strings.Count(out, ".") != 2 {
		t.Fatalf("out = %q", out)
	}
}

func TestCommandErrors(t *testing.T) {
	keyEnv := newEnv(map[string]string{envSigningKey: buildPEMKey(t, false)})
	cases := []struct {
		name string
		env  func(string) (string, bool)
		args []string
		want string
	}{
		{"no command", keyEnv, nil, "issue"},
		{"unknown command", keyEnv, []string{"renew"}, "unknown command"},
		{"no key source", newEnv(nil), []string{"public-key"}, "KEYS_PROVIDER"},
		{"bad pem", newEnv(map[string]string{envSigningKey: "nope"}), []string{"public-key"}, "PEM"},
		{"unknown provider", newEnv(map[string]string{"KEYS_PROVIDER": "hsm"}), []string{"public-key"}, "hsm"},
		{"empty ring", newEnv(map[string]string{"KEYS_PROVIDER": "local", "KEYS_LOCAL_DIR": t.TempDir()}), []string{"public-key"}, "kumi-license"},
		{"missing fields", keyEnv, []string{"issue", "-expires-at", "2099-01-01T00:00:00Z"}, "customer"},
		{"bad expiry", keyEnv, []string{"issue", "-expires-at", "tomorrow"}, "-expires-at"},
		{"bad start", keyEnv, []string{"issue", "-not-before", "today"}, "-not-before"},
		{"bad flag", keyEnv, []string{"issue", "-color"}, "color"},
		{"no embedded keys", keyEnv, []string{"verify", "-file", "x"}, "no trusted"},
		{"missing trusted file", keyEnv, []string{"verify", "-file", "x", "-trusted-keys", filepath.Join(t.TempDir(), "none.json")}, "no such file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := run(context.Background(), tc.args, tc.env, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
