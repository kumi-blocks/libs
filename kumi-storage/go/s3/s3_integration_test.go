//go:build integration

package s3_test

import (
	"context"
	"net/http"
	"os"
	"testing"

	"github.com/kumi-blocks/libs/kumi-storage/go/s3"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage/storagetest"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/miniotest"
)

const (
	plainBucket  = "conformance-plain"
	lockedBucket = "conformance-locked"
)

var server *miniotest.Server

func TestMain(m *testing.M) {
	os.Exit(testkit.Run(m, setUp))
}

func setUp(ctx context.Context, teardown *testkit.Teardown) error {
	var err error
	if server, err = miniotest.Start(ctx); err != nil {
		return err
	}
	teardown.Add(server.Terminate)
	if err = server.CreateBucket(ctx, plainBucket, false); err != nil {
		return err
	}
	return server.CreateBucket(ctx, lockedBucket, true)
}

// TestMinIOPassesTheConformanceSuite runs every case, object lock and legal hold included: MinIO implements the S3
// object lock API in full.
func TestMinIOPassesTheConformanceSuite(t *testing.T) {
	storagetest.Suite{OpenBucket: openMinIOBucket, HTTPClient: http.DefaultClient}.Run(t)
}

func openMinIOBucket(t *testing.T, kind storagetest.BucketKind) storage.Bucket {
	t.Helper()
	server.Configure(t)
	name := map[storagetest.BucketKind]string{storagetest.Plain: plainBucket, storagetest.Locked: lockedBucket, storagetest.Missing: "conformance-missing", storagetest.Unreachable: plainBucket}[kind]
	if kind == storagetest.Unreachable {
		t.Setenv("STORAGE_S3_ENDPOINT", "127.0.0.1:1")
	}
	return openBucket(t, name)
}

func openBucket(t *testing.T, name string) storage.Bucket {
	t.Helper()
	cfg, err := storage.ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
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
}

func TestSSEOnEveryPutMeetsTheEncryptionRequirement(t *testing.T) {
	server.Configure(t)
	t.Setenv("STORAGE_S3_SSE", storage.SSES3)
	b := openBucket(t, plainBucket)
	if err := b.CheckBucket(t.Context(), storage.BucketRequirements{Encryption: true}); err != nil {
		t.Fatal(err)
	}
	scoped, _ := storage.ScopeToTenant(b, storagetest.BuildRandomID())
	if _, err := scoped.Put(t.Context(), "sse.txt", http.NoBody, storage.PutOptions{Size: 0}); err != nil {
		t.Fatal(err)
	}
}
