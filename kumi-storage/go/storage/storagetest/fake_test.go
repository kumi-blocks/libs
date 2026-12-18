package storagetest_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage/storagetest"
)

func TestFakePassesTheConformanceSuite(t *testing.T) {
	storagetest.Suite{
		OpenBucket: openFakeBucket,
		Missing:    map[storagetest.Capability]string{storagetest.CapSignedURL: "the in-memory fake serves no HTTP"},
	}.Run(t)
}

func openFakeBucket(t *testing.T, kind storagetest.BucketKind) storage.Bucket {
	t.Helper()
	fake := storagetest.New()
	fake.CreateBucket("plain", storagetest.BucketOptions{Encryption: true})
	fake.CreateBucket("locked", storagetest.BucketOptions{Lock: true, Encryption: true})
	name := map[storagetest.BucketKind]string{storagetest.Plain: "plain", storagetest.Locked: "locked", storagetest.Missing: "missing", storagetest.Unreachable: "plain"}[kind]
	fake.SetUnavailable(kind == storagetest.Unreachable)
	b, err := storage.NewClient(fake, storage.Config{RequireEncryption: true}).OpenBucket(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNewBucketCountsWhatIsLeft(t *testing.T) {
	b, fake := storagetest.NewBucket(t, storagetest.BucketOptions{})
	if _, err := b.Put(t.Context(), "a.txt", strings.NewReader("a"), storage.PutOptions{Size: 1}); err != nil {
		t.Fatal(err)
	}
	if got := fake.CountObjects(storagetest.BucketName); got != 1 {
		t.Fatalf("count %d, want 1", got)
	}
	fake.SetUnavailable(true)
	if err := b.Delete(t.Context(), "a.txt"); !errors.Is(err, storage.ErrUnavailable) {
		t.Fatalf("delete while down answered %v", err)
	}
	if got := fake.CountObjects("other"); got != 0 {
		t.Fatalf("count of a missing bucket %d", got)
	}
}
