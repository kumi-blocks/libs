//go:build cloud

package gcs_test

import (
	"net/http"
	"os"
	"testing"

	"github.com/kumi-blocks/libs/kumi-storage/go/gcs"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage/storagetest"
)

// TestGCSPassesTheConformanceSuite runs the whole suite, object retention and holds included, against a test
// project. STORAGE_TEST_GCS_BUCKET is a plain bucket; STORAGE_TEST_GCS_LOCKED_BUCKET has object retention enabled.
// Credentials come from ADC; signing needs a service account key in GOOGLE_APPLICATION_CREDENTIALS or
// iam.serviceAccountTokenCreator on the attached service account.
func TestGCSPassesTheConformanceSuite(t *testing.T) {
	project, plain, locked := os.Getenv("STORAGE_TEST_GCS_PROJECT"), os.Getenv("STORAGE_TEST_GCS_BUCKET"), os.Getenv("STORAGE_TEST_GCS_LOCKED_BUCKET")
	if project == "" || plain == "" || locked == "" {
		t.Skip("STORAGE_TEST_GCS_PROJECT, STORAGE_TEST_GCS_BUCKET and STORAGE_TEST_GCS_LOCKED_BUCKET are not set")
	}
	storagetest.Suite{
		HTTPClient: http.DefaultClient,
		OpenBucket: func(t *testing.T, kind storagetest.BucketKind) storage.Bucket {
			cfg := storage.Config{Provider: gcs.ProviderName, RequireEncryption: true, GCS: storage.GCSConfig{Project: project}}
			name := map[storagetest.BucketKind]string{storagetest.Plain: plain, storagetest.Locked: locked, storagetest.Missing: "kumi-conformance-missing-" + storagetest.BuildRandomID(), storagetest.Unreachable: plain}[kind]
			if kind == storagetest.Unreachable {
				cfg.GCS.Endpoint = "http://127.0.0.1:1/storage/v1/"
			}
			client, err := storage.Open(t.Context(), cfg, gcs.Factory{})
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
