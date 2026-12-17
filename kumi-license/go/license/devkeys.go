//go:build kumi_dev

package license

import (
	"fmt"
	"os"
)

const DevTrustedKeysEnv = "LICENSE_DEV_TRUSTED_KEYS_FILE"

func readDevKeys() (TrustedKeys, error) {
	path := os.Getenv(DevTrustedKeysEnv)
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("license: %s: %w", DevTrustedKeysEnv, err)
	}
	return ParseTrustedKeys(raw)
}
