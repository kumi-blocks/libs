package keys

import (
	"os"
	"time"
)

const DefaultDEKCacheTTL = 5 * time.Minute

type Config struct {
	Provider         string
	CipherKey        string
	SigningRing      string
	SigningAlgorithm Algorithm
	DEKCacheTTL      time.Duration
	Vault            VaultConfig
	Local            LocalConfig
	AWS              AWSConfig
	Fallback         *Config
}

type VaultConfig struct {
	Address      string
	Token        string
	TransitMount string
}

type LocalConfig struct {
	Dir string
}

type AWSConfig struct {
	Region   string
	Endpoint string
}

func ConfigFromEnv() (Config, error) {
	return ConfigFromLookup(os.LookupEnv)
}

func ConfigFromLookup(lookup func(string) (string, bool)) (Config, error) {
	read := func(name string) string {
		v, _ := lookup(name)
		return v
	}
	cfg := readProviderConfig(read, "KEYS_")
	if cfg.Provider == "" {
		return Config{}, Rejectf("KEYS_PROVIDER is required")
	}
	cfg.CipherKey = read("KEYS_CIPHER_KEY")
	cfg.SigningRing = read("KEYS_SIGNING_RING")
	cfg.SigningAlgorithm = ES256
	if v := read("KEYS_SIGNING_ALGORITHM"); v != "" {
		alg, err := ParseAlgorithm(v)
		if err != nil {
			return Config{}, err
		}
		cfg.SigningAlgorithm = alg
	}
	cfg.DEKCacheTTL = DefaultDEKCacheTTL
	if v := read("KEYS_DEK_CACHE_TTL"); v != "" {
		ttl, err := time.ParseDuration(v)
		if err != nil || ttl < 0 {
			return Config{}, Rejectf("KEYS_DEK_CACHE_TTL %q is not a duration", v)
		}
		cfg.DEKCacheTTL = ttl
	}
	if name := read("KEYS_DECRYPT_FALLBACK_PROVIDER"); name != "" {
		fallback := readProviderConfig(read, "KEYS_FALLBACK_")
		fallback.Provider = name
		fallback.CipherKey = cfg.CipherKey
		fallback.SigningAlgorithm = cfg.SigningAlgorithm
		cfg.Fallback = &fallback
	}
	return cfg, nil
}

func readProviderConfig(read func(string) string, prefix string) Config {
	mount := read(prefix + "VAULT_TRANSIT_MOUNT")
	if mount == "" {
		mount = "transit"
	}
	return Config{
		Provider: read(prefix + "PROVIDER"),
		Vault: VaultConfig{
			Address:      read(prefix + "VAULT_ADDRESS"),
			Token:        read(prefix + "VAULT_TOKEN"),
			TransitMount: mount,
		},
		Local: LocalConfig{Dir: read(prefix + "LOCAL_DIR")},
		AWS: AWSConfig{
			Region:   read(prefix + "AWS_REGION"),
			Endpoint: read(prefix + "AWS_ENDPOINT"),
		},
	}
}
