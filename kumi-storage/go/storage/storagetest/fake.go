package storagetest

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
)

const (
	ProviderName = "memory"
	BucketName   = "kumi-test"
)

type BucketOptions struct {
	Lock       bool
	Encryption bool
}

// Fake is an in-memory backend with retention, legal hold and a simulated outage. It serves no signed URL.
type Fake struct {
	mu          sync.Mutex
	now         func() time.Time
	unavailable bool
	buckets     map[string]*fakeBucket
}

type fakeBucket struct {
	opts    BucketOptions
	objects map[string]*fakeObject
}

type fakeObject struct {
	data []byte
	info storage.ObjectInfo
}

var _ storage.Backend = (*Fake)(nil)

func New() *Fake {
	return &Fake{now: time.Now, buckets: map[string]*fakeBucket{}}
}

// NewBucket answers a guarded bucket named BucketName on a new fake, with encryption required.
func NewBucket(t testing.TB, opts BucketOptions) (storage.Bucket, *Fake) {
	t.Helper()
	fake := New()
	fake.CreateBucket(BucketName, opts)
	b, err := storage.NewClient(fake, storage.Config{RequireEncryption: true}).OpenBucket(context.Background(), BucketName)
	if err != nil {
		t.Fatal(err)
	}
	return b, fake
}

func (f *Fake) CreateBucket(name string, opts BucketOptions) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buckets[name] = &fakeBucket{opts: opts, objects: map[string]*fakeObject{}}
}

func (f *Fake) SetNow(now func() time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = now
}

func (f *Fake) SetUnavailable(unavailable bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unavailable = unavailable
}

// CountObjects answers how many objects the bucket holds, for tests that check nothing was left behind.
func (f *Fake) CountObjects(bucket string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b := f.buckets[bucket]; b != nil {
		return len(b.objects)
	}
	return 0
}

func (f *Fake) Name() string { return ProviderName }

func (f *Fake) OpenBucket(_ context.Context, name string) (storage.Bucket, error) {
	return &fakeHandle{fake: f, name: name}, nil
}

type fakeHandle struct {
	fake *Fake
	name string
}

// lock takes the fake's mutex and answers the bucket; the caller unlocks.
func (h *fakeHandle) lock() (*fakeBucket, error) {
	h.fake.mu.Lock()
	if h.fake.unavailable {
		h.fake.mu.Unlock()
		return nil, storage.Unavailablef("the in-memory fake is down")
	}
	b := h.fake.buckets[h.name]
	if b == nil {
		h.fake.mu.Unlock()
		return nil, storage.NotFoundf("bucket %s", h.name)
	}
	return b, nil
}

func (h *fakeHandle) Put(_ context.Context, key string, body io.Reader, opts storage.PutOptions) (storage.ObjectInfo, error) {
	data, err := io.ReadAll(body)
	if err != nil {
		return storage.ObjectInfo{}, err
	}
	b, err := h.lock()
	if err != nil {
		return storage.ObjectInfo{}, err
	}
	defer h.fake.mu.Unlock()
	if (opts.Retention != nil || opts.LegalHold) && !b.opts.Lock {
		return storage.ObjectInfo{}, storage.Rejectf("bucket %s has no object lock", h.name)
	}
	now := h.fake.now()
	if old := b.objects[key]; old != nil {
		if opts.IfAbsent {
			return storage.ObjectInfo{}, storage.Existsf("%s", key)
		}
		if isLocked(old.info, now) {
			return storage.ObjectInfo{}, storage.Lockedf("%s", key)
		}
	}
	sum := md5.Sum(data)
	info := storage.ObjectInfo{
		Key: key, Size: int64(len(data)), ContentType: opts.ContentType, ETag: hex.EncodeToString(sum[:]),
		ModifiedAt: now, SHA256: opts.Metadata[storage.MetadataSHA256], Metadata: maps.Clone(opts.Metadata), LegalHold: opts.LegalHold,
	}
	if opts.Retention != nil {
		info.RetainUntil = opts.Retention.Until
	}
	b.objects[key] = &fakeObject{data: data, info: info}
	return info, nil
}

func (h *fakeHandle) Open(_ context.Context, key string, opts storage.OpenOptions) (io.ReadCloser, storage.ObjectInfo, error) {
	b, err := h.lock()
	if err != nil {
		return nil, storage.ObjectInfo{}, err
	}
	defer h.fake.mu.Unlock()
	obj := b.objects[key]
	if obj == nil {
		return nil, storage.ObjectInfo{}, storage.NotFoundf("%s", key)
	}
	size := int64(len(obj.data))
	if opts.Offset > 0 && opts.Offset >= size {
		return nil, storage.ObjectInfo{}, storage.Rejectf("offset %d is past the end of %s", opts.Offset, key)
	}
	end := size
	if opts.Length > 0 {
		end = min(size, opts.Offset+opts.Length)
	}
	return io.NopCloser(bytes.NewReader(slices.Clone(obj.data[opts.Offset:end]))), copyInfo(obj.info), nil
}

func (h *fakeHandle) Stat(_ context.Context, key string) (storage.ObjectInfo, error) {
	b, err := h.lock()
	if err != nil {
		return storage.ObjectInfo{}, err
	}
	defer h.fake.mu.Unlock()
	obj := b.objects[key]
	if obj == nil {
		return storage.ObjectInfo{}, storage.NotFoundf("%s", key)
	}
	return copyInfo(obj.info), nil
}

func (h *fakeHandle) Delete(_ context.Context, key string) error {
	b, err := h.lock()
	if err != nil {
		return err
	}
	defer h.fake.mu.Unlock()
	obj := b.objects[key]
	if obj == nil {
		return nil
	}
	if isLocked(obj.info, h.fake.now()) {
		return storage.Lockedf("%s", key)
	}
	delete(b.objects, key)
	return nil
}

func (h *fakeHandle) List(_ context.Context, prefix, cursor string, limit int) (storage.ListPage, error) {
	b, err := h.lock()
	if err != nil {
		return storage.ListPage{}, err
	}
	defer h.fake.mu.Unlock()
	var keys []string
	for k := range b.objects {
		if strings.HasPrefix(k, prefix) && k > cursor {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	page := storage.ListPage{}
	for i, k := range keys {
		if i == limit {
			page.Cursor = keys[i-1]
			break
		}
		info := b.objects[k].info
		page.Objects = append(page.Objects, storage.ObjectInfo{Key: k, Size: info.Size, ETag: info.ETag, ModifiedAt: info.ModifiedAt})
	}
	return page, nil
}

func (h *fakeHandle) SignGetURL(context.Context, string, time.Duration, storage.SignOptions) (string, error) {
	return "", storage.Rejectf("the in-memory fake serves no URL")
}

func (h *fakeHandle) SignPutURL(context.Context, string, time.Duration, storage.SignOptions) (string, error) {
	return "", storage.Rejectf("the in-memory fake serves no URL")
}

func (h *fakeHandle) SetLegalHold(_ context.Context, key string, on bool) error {
	b, err := h.lock()
	if err != nil {
		return err
	}
	defer h.fake.mu.Unlock()
	if !b.opts.Lock {
		return storage.Rejectf("bucket %s has no object lock", h.name)
	}
	obj := b.objects[key]
	if obj == nil {
		return storage.NotFoundf("%s", key)
	}
	obj.info.LegalHold = on
	return nil
}

func (h *fakeHandle) CheckBucket(_ context.Context, req storage.BucketRequirements) error {
	b, err := h.lock()
	if err != nil {
		return err
	}
	defer h.fake.mu.Unlock()
	if req.Lock && !b.opts.Lock {
		return storage.Rejectf("bucket %s has no object lock", h.name)
	}
	if req.Encryption && !b.opts.Encryption {
		return storage.Rejectf("bucket %s has no encryption at rest", h.name)
	}
	return nil
}

func isLocked(info storage.ObjectInfo, now time.Time) bool {
	return info.LegalHold || info.RetainUntil.After(now)
}

func copyInfo(info storage.ObjectInfo) storage.ObjectInfo {
	info.Metadata = maps.Clone(info.Metadata)
	return info
}
