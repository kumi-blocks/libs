//go:build kumi_dev

package license_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kumi-blocks/libs/kumi-license/go/license"
	"github.com/kumi-blocks/libs/kumi-license/go/license/licensetest"
)

func TestADevBuildTrustsTheKeysOfTheDevFile(t *testing.T) {
	issuer := licensetest.NewIssuer(t)
	pub := issuer.BuildTrustedKeys()[issuer.KeyID()]
	entry, err := license.BuildTrustedKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "keys.json")
	if err := os.WriteFile(path, []byte(`{"keys":[`+string(entry)+`]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(license.DevTrustedKeysEnv, path)

	trusted, err := license.LoadTrustedKeys()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := trusted[issuer.KeyID()]; !ok {
		t.Fatalf("trusted = %v, want %s", trusted, issuer.KeyID())
	}
}

func TestADevBuildRefusesAMissingDevFile(t *testing.T) {
	t.Setenv(license.DevTrustedKeysEnv, filepath.Join(t.TempDir(), "missing.json"))
	if _, err := license.LoadTrustedKeys(); err == nil {
		t.Fatal("accepted a missing file")
	}
}
