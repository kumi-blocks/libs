//go:build integration

package gcs_test

import (
	"context"
	"os"
	"testing"

	"github.com/kumi-blocks/libs/kumi-storage/go/gcs"
	"github.com/kumi-blocks/libs/kumi-storage/go/gcs/gcstest"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage/storagetest"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
)

const plainBucket = "conformance-plain"

var server *gcstest.Server

func TestMain(m *testing.M) {
	os.Exit(testkit.Run(m, setUp))
}

func setUp(ctx context.Context, teardown *testkit.Teardown) error {
	var err error
	if server, err = gcstest.Start(ctx); err != nil {
		return err
	}
	teardown.Add(server.Terminate)
	return server.CreateBucket(ctx, plainBucket)
}

// TestFakeGCSServerPassesTheConformanceSuite covers what fake-gcs-server implements: objects, ifGenerationMatch=0,
// ranges and paged listing. Retention, holds and signed URLs are proven only by the real-cloud job.
func TestFakeGCSServerPassesTheConformanceSuite(t *testing.T) {
	storagetest.Suite{
		OpenBucket: openFakeGCSBucket,
		Missing: map[storagetest.Capability]string{
			storagetest.CapWORM:      "fake-gcs-server 1.56 drops a bucket's objectRetention: no bucket reports object retention enabled",
			storagetest.CapLock:      "fake-gcs-server 1.56 stores and reports an object's retention but deletes the object before it ends",
			storagetest.CapLegalHold: "fake-gcs-server 1.56 drops temporaryHold: the object is neither held nor reported as such",
			storagetest.CapSignedURL: "fake-gcs-server 1.56 checks no signature and refuses a signed PUT (400 invalid uploadType); the emulator client has no key to sign with",
		},
	}.Run(t)
}

func openFakeGCSBucket(t *testing.T, kind storagetest.BucketKind) storage.Bucket {
	t.Helper()
	server.Configure(t)
	name := map[storagetest.BucketKind]string{storagetest.Plain: plainBucket, storagetest.Locked: plainBucket, storagetest.Missing: "conformance-missing", storagetest.Unreachable: plainBucket}[kind]
	if kind == storagetest.Unreachable {
		t.Setenv("STORAGE_GCS_ENDPOINT", "http://127.0.0.1:1/storage/v1/")
	}
	cfg, err := storage.ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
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
}
