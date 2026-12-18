//go:build cloud

package azblob_test

import (
	"net/http"
	"os"
	"testing"

	"github.com/kumi-blocks/libs/kumi-storage/go/azblob"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage/storagetest"
)

// TestAzurePassesTheConformanceSuite runs the whole suite, immutability and legal hold included, against a test
// account with versioning on. STORAGE_TEST_AZURE_CONTAINER is a plain container; STORAGE_TEST_AZURE_LOCKED_CONTAINER
// has version-level immutability. The credential is DefaultAzureCredential (az login, workload identity), which signs
// URLs with a user delegation key and needs Storage Blob Data Contributor on the account.
func TestAzurePassesTheConformanceSuite(t *testing.T) {
	accountURL, plain, locked := os.Getenv("STORAGE_TEST_AZURE_ACCOUNT_URL"), os.Getenv("STORAGE_TEST_AZURE_CONTAINER"), os.Getenv("STORAGE_TEST_AZURE_LOCKED_CONTAINER")
	if accountURL == "" || plain == "" || locked == "" {
		t.Skip("STORAGE_TEST_AZURE_ACCOUNT_URL, STORAGE_TEST_AZURE_CONTAINER and STORAGE_TEST_AZURE_LOCKED_CONTAINER are not set")
	}
	storagetest.Suite{
		HTTPClient:       http.DefaultClient,
		SignedPutHeaders: http.Header{"X-Ms-Blob-Type": {"BlockBlob"}},
		OpenBucket: func(t *testing.T, kind storagetest.BucketKind) storage.Bucket {
			cfg := storage.Config{Provider: azblob.ProviderName, RequireEncryption: true, Azure: storage.AzureConfig{AccountURL: accountURL}}
			name := map[storagetest.BucketKind]string{storagetest.Plain: plain, storagetest.Locked: locked, storagetest.Missing: "kumi-conformance-missing", storagetest.Unreachable: plain}[kind]
			if kind == storagetest.Unreachable {
				cfg.Azure.AccountURL = "http://127.0.0.1:1/unreachable"
			}
			client, err := storage.Open(t.Context(), cfg, azblob.Factory{})
			if err != nil {
				t.Fatal(err)
			}
			b, err := client.OpenBucket(t.Context(), name)
			if err != nil {
				t.Fatal(err)
			}
			return b
		},
	}.Run(t)
}
