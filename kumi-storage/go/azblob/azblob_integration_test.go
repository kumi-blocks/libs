//go:build integration

package azblob_test

import (
	"context"
	"net/http"
	"os"
	"testing"

	"github.com/kumi-blocks/libs/kumi-storage/go/azblob"
	"github.com/kumi-blocks/libs/kumi-storage/go/azblob/azuritetest"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage/storagetest"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
)

const plainContainer = "conformance-plain"

var server *azuritetest.Server

func TestMain(m *testing.M) {
	os.Exit(testkit.Run(m, setUp))
}

func setUp(ctx context.Context, teardown *testkit.Teardown) error {
	var err error
	if server, err = azuritetest.Start(ctx); err != nil {
		return err
	}
	teardown.Add(server.Terminate)
	return server.CreateContainer(ctx, plainContainer)
}

// TestAzuritePassesTheConformanceSuite covers what Azurite implements: blobs, conditional writes, ranges and shared key
// SAS. Immutability and legal hold are proven only by the real-cloud job.
func TestAzuritePassesTheConformanceSuite(t *testing.T) {
	storagetest.Suite{
		OpenBucket:       openAzuriteBucket,
		HTTPClient:       http.DefaultClient,
		SignedPutHeaders: http.Header{"X-Ms-Blob-Type": {"BlockBlob"}},
		Missing: map[storagetest.Capability]string{
			storagetest.CapWORM:      "Azurite 3.38 creates no container with version-level immutability",
			storagetest.CapLock:      "Azurite 3.38 accepts the immutability policy headers and ignores them: the blob is neither retained nor reported as such",
			storagetest.CapLegalHold: "Azurite 3.38 accepts the legal hold header and ignores it: the blob is neither held nor reported as such",
		},
	}.Run(t)
}

func openAzuriteBucket(t *testing.T, kind storagetest.BucketKind) storage.Bucket {
	t.Helper()
	server.Configure(t)
	name := map[storagetest.BucketKind]string{storagetest.Plain: plainContainer, storagetest.Locked: plainContainer, storagetest.Missing: "conformance-missing", storagetest.Unreachable: plainContainer}[kind]
	if kind == storagetest.Unreachable {
		t.Setenv("STORAGE_AZURE_ACCOUNT_URL", "http://127.0.0.1:1/"+azuritetest.AccountName)
	}
	cfg, err := storage.ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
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
}
