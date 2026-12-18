//go:build cloud

package s3_test

import (
	"net/http"
	"os"
	"testing"

	"github.com/kumi-blocks/libs/kumi-storage/go/s3"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage/storagetest"
)

// TestAWSPassesTheConformanceSuite runs the whole suite, object lock included, against a test account. The buckets
// exist beforehand: STORAGE_TEST_AWS_BUCKET plain with default encryption, STORAGE_TEST_AWS_LOCKED_BUCKET with object
// lock. Credentials come from the AWS chain (environment, profile, IRSA).
func TestAWSPassesTheConformanceSuite(t *testing.T) {
	region, plain, locked := os.Getenv("STORAGE_TEST_AWS_REGION"), os.Getenv("STORAGE_TEST_AWS_BUCKET"), os.Getenv("STORAGE_TEST_AWS_LOCKED_BUCKET")
	if region == "" || plain == "" || locked == "" {
		t.Skip("STORAGE_TEST_AWS_REGION, STORAGE_TEST_AWS_BUCKET and STORAGE_TEST_AWS_LOCKED_BUCKET are not set")
	}
	storagetest.Suite{
		HTTPClient: http.DefaultClient,
		OpenBucket: func(t *testing.T, kind storagetest.BucketKind) storage.Bucket {
			cfg := storage.Config{Provider: s3.ProviderName, RequireEncryption: true, S3: storage.S3Config{Region: region, Secure: true}}
			name := map[storagetest.BucketKind]string{storagetest.Plain: plain, storagetest.Locked: locked, storagetest.Missing: "kumi-conformance-missing-" + storagetest.BuildRandomID(), storagetest.Unreachable: plain}[kind]
			if kind == storagetest.Unreachable {
				cfg.S3.Endpoint = "http://127.0.0.1:1"
			}
			client, err := storage.Open(t.Context(), cfg, s3.Factory{})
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
