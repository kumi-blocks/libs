package storage_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
	"github.com/kumi-blocks/libs/kumi-storage/go/storage/storagetest"
)

type fakeFactory struct {
	fake *storagetest.Fake
	err  error
}

func (f fakeFactory) Name() string { return storagetest.ProviderName }

func (f fakeFactory) Open(context.Context, storage.Config) (storage.Backend, error) {
	return f.fake, f.err
}

func TestOpenPicksTheFactoryOfTheProvider(t *testing.T) {
	fake := storagetest.New()
	client, err := storage.Open(t.Context(), storage.Config{Provider: storagetest.ProviderName}, fakeFactory{fake: fake})
	if err != nil {
		t.Fatal(err)
	}
	if client.Provider() != storagetest.ProviderName {
		t.Fatalf("provider %s", client.Provider())
	}
	if _, err = storage.Open(t.Context(), storage.Config{Provider: "s3"}, fakeFactory{fake: fake}); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("open without the factory answered %v", err)
	}
	down := storage.Unavailablef("down")
	if _, err = storage.Open(t.Context(), storage.Config{Provider: storagetest.ProviderName}, fakeFactory{err: down}); !errors.Is(err, storage.ErrUnavailable) {
		t.Fatalf("open of a failing factory answered %v", err)
	}
	if _, err = client.OpenBucket(t.Context(), "Not_A_Bucket"); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("open of a bad bucket name answered %v", err)
	}
}

func TestCheckBucketSkipsEncryptionWhenNotRequired(t *testing.T) {
	fake := storagetest.New()
	fake.CreateBucket("plain", storagetest.BucketOptions{})
	relaxed, _ := storage.NewClient(fake, storage.Config{RequireEncryption: false}).OpenBucket(t.Context(), "plain")
	if err := relaxed.CheckBucket(t.Context(), storage.BucketRequirements{Encryption: true}); err != nil {
		t.Fatalf("relaxed check answered %v", err)
	}
	strict, _ := storage.NewClient(fake, storage.Config{RequireEncryption: true}).OpenBucket(t.Context(), "plain")
	if err := strict.CheckBucket(t.Context(), storage.BucketRequirements{Encryption: true}); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("strict check answered %v", err)
	}
}

// corruptingBackend serves another body than the one written, as a damaged disk would.
type corruptingBackend struct {
	*storagetest.Fake
}

func (c corruptingBackend) OpenBucket(ctx context.Context, name string) (storage.Bucket, error) {
	b, err := c.Fake.OpenBucket(ctx, name)
	return corruptingBucket{b}, err
}

type corruptingBucket struct {
	storage.Bucket
}

func (c corruptingBucket) Open(ctx context.Context, key string, opts storage.OpenOptions) (io.ReadCloser, storage.ObjectInfo, error) {
	_, info, err := c.Bucket.Open(ctx, key, opts)
	return io.NopCloser(strings.NewReader("tampered!")), info, err
}

func TestOpenFailsAReadWhoseDigestDiffers(t *testing.T) {
	fake := storagetest.New()
	fake.CreateBucket("files", storagetest.BucketOptions{})
	b, _ := storage.NewClient(corruptingBackend{fake}, storage.Config{}).OpenBucket(t.Context(), "files")
	sum := sha256.Sum256([]byte("original!"))
	if _, err := b.Put(t.Context(), "a.txt", strings.NewReader("original!"), storage.PutOptions{Size: 9, SHA256: hex.EncodeToString(sum[:])}); err != nil {
		t.Fatal(err)
	}
	body, _, err := b.Open(t.Context(), "a.txt", storage.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadAll(body); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("read of a tampered object answered %v", err)
	}
	ranged, _, err := b.Open(t.Context(), "a.txt", storage.OpenOptions{Offset: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadAll(ranged); err != nil {
		t.Fatalf("a range is not checked against the digest, got %v", err)
	}
}

func TestPutRemovesAnObjectWhoseDigestFailedAfterTheProviderStoredIt(t *testing.T) {
	fake := storagetest.New()
	fake.CreateBucket("files", storagetest.BucketOptions{})
	b, _ := storage.NewClient(eagerBackend{fake}, storage.Config{}).OpenBucket(t.Context(), "files")
	wrong := sha256.Sum256([]byte("other"))
	_, err := b.Put(t.Context(), "a.txt", strings.NewReader("body"), storage.PutOptions{Size: 4, SHA256: hex.EncodeToString(wrong[:])})
	if !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("put answered %v", err)
	}
	if n := fake.CountObjects("files"); n != 0 {
		t.Fatalf("%d objects left", n)
	}
}

// eagerBackend stores what it read even when the read failed, as a provider that commits early would.
type eagerBackend struct {
	*storagetest.Fake
}

func (e eagerBackend) OpenBucket(ctx context.Context, name string) (storage.Bucket, error) {
	b, err := e.Fake.OpenBucket(ctx, name)
	return eagerBucket{b}, err
}

type eagerBucket struct {
	storage.Bucket
}

func (e eagerBucket) Put(ctx context.Context, key string, body io.Reader, opts storage.PutOptions) (storage.ObjectInfo, error) {
	data, _ := io.ReadAll(body)
	return e.Bucket.Put(ctx, key, strings.NewReader(string(data)), opts)
}
