package storage_test

import (
	"errors"
	"testing"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
)

func lookupOf(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	}
}

func TestConfigFromLookupReadsEveryVariable(t *testing.T) {
	cfg, err := storage.ConfigFromLookup(lookupOf(map[string]string{
		"STORAGE_PROVIDER":           "s3",
		"STORAGE_REQUIRE_ENCRYPTION": "false",
		"STORAGE_S3_ENDPOINT":        "minio:9000",
		"STORAGE_S3_REGION":          "sa-east-1",
		"STORAGE_S3_SECURE":          "false",
		"STORAGE_S3_PATH_STYLE":      "true",
		"STORAGE_S3_ACCESS_KEY":      "k",
		"STORAGE_S3_SECRET_KEY":      "s",
		"STORAGE_S3_SSE":             "kms",
		"STORAGE_S3_KMS_KEY_ID":      "alias/kumi",
		"STORAGE_AZURE_ACCOUNT_URL":  "https://acct.blob.core.windows.net",
		"STORAGE_AZURE_ACCOUNT_KEY":  "a2V5",
		"STORAGE_GCS_PROJECT":        "kumi",
		"STORAGE_GCS_ENDPOINT":       "http://gcs:4443/storage/v1/",
		"STORAGE_LOCAL_DIR":          "/data",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := storage.Config{
		Provider: "s3",
		S3: storage.S3Config{
			Endpoint: "minio:9000", Region: "sa-east-1", PathStyle: true, AccessKey: "k", SecretKey: "s", SSE: storage.SSEKMS, KMSKeyID: "alias/kumi",
		},
		Azure: storage.AzureConfig{AccountURL: "https://acct.blob.core.windows.net", AccountKey: "a2V5"},
		GCS:   storage.GCSConfig{Project: "kumi", Endpoint: "http://gcs:4443/storage/v1/"},
		Local: storage.LocalConfig{Dir: "/data"},
	}
	if cfg != want {
		t.Fatalf("got %+v\nwant %+v", cfg, want)
	}
}

func TestConfigFromLookupDefaults(t *testing.T) {
	cfg, err := storage.ConfigFromLookup(lookupOf(map[string]string{"STORAGE_PROVIDER": "azure"}))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.RequireEncryption || !cfg.S3.Secure || cfg.S3.PathStyle {
		t.Fatalf("got %+v", cfg)
	}
}

func TestConfigFromLookupRefusesBadValues(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"no provider":           {},
		"unknown provider":      {"STORAGE_PROVIDER": "ftp"},
		"bad boolean":           {"STORAGE_PROVIDER": "s3", "STORAGE_S3_SECURE": "maybe"},
		"bad encryption flag":   {"STORAGE_PROVIDER": "s3", "STORAGE_REQUIRE_ENCRYPTION": "sim"},
		"bad path style":        {"STORAGE_PROVIDER": "s3", "STORAGE_S3_PATH_STYLE": "2"},
		"bad sse":               {"STORAGE_PROVIDER": "s3", "STORAGE_S3_SSE": "aes"},
		"kms key without kms":   {"STORAGE_PROVIDER": "s3", "STORAGE_S3_SSE": "s3", "STORAGE_S3_KMS_KEY_ID": "k"},
		"access without secret": {"STORAGE_PROVIDER": "s3", "STORAGE_S3_ACCESS_KEY": "k"},
	} {
		if _, err := storage.ConfigFromLookup(lookupOf(env)); !errors.Is(err, storage.ErrRejected) {
			t.Fatalf("%s: got %v, want ErrRejected", name, err)
		}
	}
}

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("STORAGE_PROVIDER", "local")
	t.Setenv("STORAGE_LOCAL_DIR", "/tmp/kumi")
	cfg, err := storage.ConfigFromEnv()
	if err != nil || cfg.Local.Dir != "/tmp/kumi" {
		t.Fatalf("got %+v, %v", cfg, err)
	}
}
