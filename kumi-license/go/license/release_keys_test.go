//go:build !kumi_dev

package license_test

import (
	"path/filepath"
	"testing"

	"github.com/kumi-blocks/libs/kumi-license/go/license"
)

func TestAReleaseBuildIgnoresTheDevKeysFile(t *testing.T) {
	t.Setenv("LICENSE_DEV_TRUSTED_KEYS_FILE", filepath.Join(t.TempDir(), "missing.json"))
	trusted, err := license.LoadTrustedKeys()
	if err != nil {
		t.Fatal(err)
	}
	embedded, err := license.LoadEmbeddedKeys()
	if err != nil {
		t.Fatal(err)
	}
	if len(trusted) != len(embedded) {
		t.Fatalf("trusted %d keys, embedded %d", len(trusted), len(embedded))
	}
}
