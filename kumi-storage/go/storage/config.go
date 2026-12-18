package storage

import (
	"os"
	"strconv"
)

const (
	SSES3  = "s3"
	SSEKMS = "kms"
)

type Config struct {
	Provider          string
	RequireEncryption bool
	S3                S3Config
	Azure             AzureConfig
	GCS               GCSConfig
	Local             LocalConfig
}

type S3Config struct {
	// Endpoint is host[:port], or a URL whose scheme overrides Secure. Empty means AWS.
	Endpoint  string
	Region    string
	Secure    bool
	PathStyle bool
	// AccessKey and SecretKey are for MinIO and Ceph only; on AWS the SDK chain (IRSA, instance profile) answers.
	AccessKey string
	SecretKey string
	SSE       string
	KMSKeyID  string
}

type AzureConfig struct {
	AccountURL string
	// AccountKey is for Azurite only; elsewhere DefaultAzureCredential (workload identity) answers.
	AccountKey string
}

type GCSConfig struct {
	Project string
	// Endpoint is for the emulator only; elsewhere Application Default Credentials (workload identity) answer.
	Endpoint string
}

type LocalConfig struct {
	Dir string
}

func ConfigFromEnv() (Config, error) {
	return ConfigFromLookup(os.LookupEnv)
}

func ConfigFromLookup(lookup func(string) (string, bool)) (Config, error) {
	read := func(name string) string {
		v, _ := lookup(name)
		return v
	}
	cfg := Config{
		Provider: read("STORAGE_PROVIDER"),
		S3: S3Config{
			Endpoint:  read("STORAGE_S3_ENDPOINT"),
			Region:    read("STORAGE_S3_REGION"),
			AccessKey: read("STORAGE_S3_ACCESS_KEY"),
			SecretKey: read("STORAGE_S3_SECRET_KEY"),
			SSE:       read("STORAGE_S3_SSE"),
			KMSKeyID:  read("STORAGE_S3_KMS_KEY_ID"),
		},
		Azure: AzureConfig{AccountURL: read("STORAGE_AZURE_ACCOUNT_URL"), AccountKey: read("STORAGE_AZURE_ACCOUNT_KEY")},
		GCS:   GCSConfig{Project: read("STORAGE_GCS_PROJECT"), Endpoint: read("STORAGE_GCS_ENDPOINT")},
		Local: LocalConfig{Dir: read("STORAGE_LOCAL_DIR")},
	}
	switch cfg.Provider {
	case "":
		return Config{}, Rejectf("STORAGE_PROVIDER is required")
	case "s3", "azure", "gcs", "local":
	default:
		return Config{}, Rejectf("STORAGE_PROVIDER %q is not s3, azure, gcs or local", cfg.Provider)
	}
	var err error
	if cfg.RequireEncryption, err = parseBool(read, "STORAGE_REQUIRE_ENCRYPTION", true); err != nil {
		return Config{}, err
	}
	if cfg.S3.Secure, err = parseBool(read, "STORAGE_S3_SECURE", true); err != nil {
		return Config{}, err
	}
	if cfg.S3.PathStyle, err = parseBool(read, "STORAGE_S3_PATH_STYLE", false); err != nil {
		return Config{}, err
	}
	switch cfg.S3.SSE {
	case "", SSES3, SSEKMS:
	default:
		return Config{}, Rejectf("STORAGE_S3_SSE %q is not s3 or kms", cfg.S3.SSE)
	}
	if cfg.S3.KMSKeyID != "" && cfg.S3.SSE != SSEKMS {
		return Config{}, Rejectf("STORAGE_S3_KMS_KEY_ID needs STORAGE_S3_SSE=kms")
	}
	if (cfg.S3.AccessKey == "") != (cfg.S3.SecretKey == "") {
		return Config{}, Rejectf("STORAGE_S3_ACCESS_KEY and STORAGE_S3_SECRET_KEY go together")
	}
	return cfg, nil
}

func parseBool(read func(string) string, name string, fallback bool) (bool, error) {
	v := read(name)
	if v == "" {
		return fallback, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, Rejectf("%s %q is not a boolean", name, v)
	}
	return b, nil
}
