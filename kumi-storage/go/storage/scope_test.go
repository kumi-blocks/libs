package storage_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage/storagetest"
)

func TestScopeAndClassTagEveryObject(t *testing.T) {
	raw, _ := storagetest.NewBucket(t, storagetest.BucketOptions{})
	classed, err := storage.MarkClass(raw, "kiroku-exports")
	if err != nil {
		t.Fatal(err)
	}
	scoped, err := storage.ScopeToTenant(classed, "tenant-1")
	if err != nil {
		t.Fatal(err)
	}
	info, err := scoped.Put(t.Context(), "e1", strings.NewReader("x"), storage.PutOptions{
		Size: 1, Metadata: map[string]string{storage.MetadataTenant: "forged", "origin": "test"},
	})
	if err != nil || info.Key != "e1" {
		t.Fatalf("put answered %+v, %v", info, err)
	}
	stat, err := raw.Stat(t.Context(), "tenant-1/e1")
	if err != nil {
		t.Fatal(err)
	}
	if stat.Metadata[storage.MetadataTenant] != "tenant-1" || stat.Metadata[storage.MetadataClass] != "kiroku-exports" || stat.Metadata["origin"] != "test" {
		t.Fatalf("metadata %v", stat.Metadata)
	}
	if _, err = scoped.SignGetURL(t.Context(), "e1", 0, storage.SignOptions{}); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("sign with no ttl answered %v", err)
	}
	if err = scoped.CheckBucket(t.Context(), storage.BucketRequirements{}); err != nil {
		t.Fatal(err)
	}
	if _, err = storage.MarkClass(raw, "a/b"); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("class a/b answered %v", err)
	}
	if _, err = scoped.List(t.Context(), "../", "", 0); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("list of ../ answered %v", err)
	}
	if err = scoped.SetLegalHold(t.Context(), "", true); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("hold of an empty key answered %v", err)
	}
	if _, err = scoped.SignPutURL(t.Context(), "/x", 1, storage.SignOptions{}); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("sign of /x answered %v", err)
	}
}
