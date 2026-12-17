package keys_test

import (
	"errors"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
)

func TestConfigFromLookupReadsEveryVariable(t *testing.T) {
	cfg, err := keys.ConfigFromLookup(lookupOf(map[string]string{
		"KEYS_PROVIDER":                  "vault",
		"KEYS_CIPHER_KEY":                "kagi-totp",
		"KEYS_SIGNING_RING":              "kumi-token-signing",
		"KEYS_SIGNING_ALGORITHM":         "ES256",
		"KEYS_DEK_CACHE_TTL":             "90s",
		"KEYS_VAULT_ADDRESS":             "http://vault:8200",
		"KEYS_VAULT_TOKEN":               "t",
		"KEYS_DECRYPT_FALLBACK_PROVIDER": "local",
		"KEYS_FALLBACK_LOCAL_DIR":        "/keys",
		"KEYS_AWS_REGION":                "sa-east-1",
		"KEYS_AWS_ENDPOINT":              "http://kms:8080",
	}))
	if err != nil {
		t.Fatal(err)
	}

	if cfg.Provider != "vault" || cfg.CipherKey != "kagi-totp" || cfg.SigningRing != "kumi-token-signing" ||
		cfg.SigningAlgorithm != keys.ES256 || cfg.DEKCacheTTL != 90*time.Second {
		t.Fatalf("got %+v", cfg)
	}
	if cfg.Vault != (keys.VaultConfig{Address: "http://vault:8200", Token: "t", TransitMount: "transit"}) {
		t.Fatalf("got %+v", cfg.Vault)
	}
	if cfg.AWS != (keys.AWSConfig{Region: "sa-east-1", Endpoint: "http://kms:8080"}) {
		t.Fatalf("got %+v", cfg.AWS)
	}
	if cfg.Fallback == nil || cfg.Fallback.Provider != "local" || cfg.Fallback.Local.Dir != "/keys" || cfg.Fallback.CipherKey != "kagi-totp" {
		t.Fatalf("got %+v", cfg.Fallback)
	}
}

func TestConfigFromLookupDefaults(t *testing.T) {
	cfg, err := keys.ConfigFromLookup(lookupOf(map[string]string{"KEYS_PROVIDER": "local"}))
	if err != nil {
		t.Fatal(err)
	}

	if cfg.SigningAlgorithm != keys.ES256 || cfg.DEKCacheTTL != keys.DefaultDEKCacheTTL || cfg.Fallback != nil {
		t.Fatalf("got %+v", cfg)
	}
}

func TestConfigFromLookupRefusesBadValues(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"no provider":   {},
		"bad algorithm": {"KEYS_PROVIDER": "local", "KEYS_SIGNING_ALGORITHM": "RS256"},
		"bad ttl":       {"KEYS_PROVIDER": "local", "KEYS_DEK_CACHE_TTL": "soon"},
		"negative ttl":  {"KEYS_PROVIDER": "local", "KEYS_DEK_CACHE_TTL": "-1s"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := keys.ConfigFromLookup(lookupOf(env)); !errors.Is(err, keys.ErrRejected) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestConfigFromEnvReadsTheProcessEnvironment(t *testing.T) {
	t.Setenv("KEYS_PROVIDER", "local")

	cfg, err := keys.ConfigFromEnv()

	if err != nil || cfg.Provider != "local" {
		t.Fatalf("got %+v, %v", cfg, err)
	}
}
