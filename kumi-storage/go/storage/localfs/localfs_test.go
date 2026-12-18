package localfs_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage/localfs"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage/storagetest"
)

func TestLocalFSPassesTheConformanceSuite(t *testing.T) {
	storagetest.Suite{
		OpenBucket: openLocalBucket,
		Missing: map[storagetest.Capability]string{
			storagetest.CapWORM:       "localfs is not WORM: CheckBucket with Lock always fails",
			storagetest.CapSignedURL:  "localfs serves no URL",
			storagetest.CapEncryption: "localfs does not encrypt at rest",
			storagetest.CapOutage:     "a local directory does not go down",
		},
	}.Run(t)
}

func openLocalBucket(t *testing.T, kind storagetest.BucketKind) storage.Bucket {
	t.Helper()
	dir := t.TempDir()
	client, err := storage.Open(context.Background(), storage.Config{Provider: "local", Local: storage.LocalConfig{Dir: dir}}, localfs.Factory{})
	if err != nil {
		t.Fatal(err)
	}
	backend, _ := localfs.New(dir)
	if err = backend.CreateBucket("plain", false); err != nil {
		t.Fatal(err)
	}
	if err = backend.CreateBucket("locked", true); err != nil {
		t.Fatal(err)
	}
	name := map[storagetest.BucketKind]string{storagetest.Plain: "plain", storagetest.Locked: "locked", storagetest.Missing: "missing"}[kind]
	b, err := client.OpenBucket(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLocalFSRefusesWhatItCannotBe(t *testing.T) {
	b := openLocalBucket(t, storagetest.Locked)
	if err := b.CheckBucket(t.Context(), storage.BucketRequirements{Lock: true}); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("lock check answered %v", err)
	}
	if _, err := b.Put(t.Context(), "x.meta.json", strings.NewReader("x"), storage.PutOptions{Size: 1}); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("put of a reserved key answered %v", err)
	}
	if _, err := localfs.New(""); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("new without a directory answered %v", err)
	}
}

func TestLocalFSKeepsAFileAndItsMetadata(t *testing.T) {
	dir := t.TempDir()
	backend, _ := localfs.New(dir)
	if err := backend.CreateBucket("files", false); err != nil {
		t.Fatal(err)
	}
	b, err := storage.NewClient(backend, storage.Config{}).OpenBucket(t.Context(), "files")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.Put(t.Context(), "a/b.txt", strings.NewReader("hi"), storage.PutOptions{Size: 2}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"b.txt", "b.txt.meta.json"} {
		if _, err := os.Stat(filepath.Join(dir, "files", "a", name)); err != nil {
			t.Fatal(err)
		}
	}
}
