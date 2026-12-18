package localfs

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
)

const (
	ProviderName = "local"
	metaSuffix   = ".meta.json"
	// lockMarker in a bucket directory simulates object lock: retention and legal hold are kept and Delete honors
	// them, but CheckBucket with Lock still fails, because a file on disk is not WORM.
	lockMarker = ".kumi-lock"
	tempPrefix = ".kumi-tmp-"
	dirMode    = 0o750
	fileMode   = 0o640
)

type Factory struct{}

func (Factory) Name() string { return ProviderName }

func (Factory) Open(_ context.Context, cfg storage.Config) (storage.Backend, error) {
	return New(cfg.Local.Dir)
}

// Backend keeps each bucket as a directory under dir, each object as a file with a .meta.json beside it. It is for
// development and unit tests only.
type Backend struct {
	dir string
	mu  sync.Mutex
}

func New(dir string) (*Backend, error) {
	if dir == "" {
		return nil, storage.Rejectf("STORAGE_LOCAL_DIR is required with STORAGE_PROVIDER=local")
	}
	return &Backend{dir: dir}, nil
}

// CreateBucket makes the bucket directory; lock simulates object lock in it.
func (b *Backend) CreateBucket(name string, lock bool) error {
	if err := storage.ValidateBucketName(name); err != nil {
		return err
	}
	path := filepath.Join(b.dir, name)
	if err := os.MkdirAll(path, dirMode); err != nil {
		return storage.Rejectf("create bucket %s: %v", name, err)
	}
	if lock {
		if err := os.WriteFile(filepath.Join(path, lockMarker), nil, fileMode); err != nil {
			return storage.Rejectf("create bucket %s: %v", name, err)
		}
	}
	return nil
}

func (b *Backend) Name() string { return ProviderName }

func (b *Backend) OpenBucket(_ context.Context, name string) (storage.Bucket, error) {
	return &bucket{backend: b, name: name, root: filepath.Join(b.dir, name)}, nil
}

type bucket struct {
	backend *Backend
	name    string
	root    string
}

type meta struct {
	ContentType string            `json:"content_type,omitempty"`
	Size        int64             `json:"size"`
	ETag        string            `json:"etag"`
	ModifiedAt  time.Time         `json:"modified_at"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	RetainUntil time.Time         `json:"retain_until,omitzero"`
	LegalHold   bool              `json:"legal_hold,omitempty"`
}

func (m meta) toInfo(key string) storage.ObjectInfo {
	return storage.ObjectInfo{
		Key: key, Size: m.Size, ContentType: m.ContentType, ETag: m.ETag, ModifiedAt: m.ModifiedAt,
		SHA256: m.Metadata[storage.MetadataSHA256], Metadata: m.Metadata, RetainUntil: m.RetainUntil, LegalHold: m.LegalHold,
	}
}

func (b *bucket) checkRoot() error {
	info, err := os.Stat(b.root)
	if err != nil || !info.IsDir() {
		return storage.NotFoundf("bucket %s", b.name)
	}
	return nil
}

func (b *bucket) buildPath(key string) (string, error) {
	if strings.HasSuffix(key, metaSuffix) || strings.Contains("/"+key, "/"+tempPrefix) || key == lockMarker {
		return "", storage.Rejectf("key %q is reserved by localfs", key)
	}
	return filepath.Join(b.root, filepath.FromSlash(key)), nil
}

func (b *bucket) isLockSimulated() bool {
	_, err := os.Stat(filepath.Join(b.root, lockMarker))
	return err == nil
}

func (b *bucket) readMeta(path, key string) (meta, error) {
	raw, err := os.ReadFile(path + metaSuffix)
	if errors.Is(err, fs.ErrNotExist) {
		return meta{}, storage.NotFoundf("%s", key)
	}
	if err != nil {
		return meta{}, storage.Rejectf("read %s: %v", key, err)
	}
	var m meta
	if err = json.Unmarshal(raw, &m); err != nil {
		return meta{}, storage.Rejectf("read %s: %v", key, err)
	}
	return m, nil
}

func (b *bucket) Put(_ context.Context, key string, body io.Reader, opts storage.PutOptions) (storage.ObjectInfo, error) {
	if err := b.checkRoot(); err != nil {
		return storage.ObjectInfo{}, err
	}
	path, err := b.buildPath(key)
	if err != nil {
		return storage.ObjectInfo{}, err
	}
	if (opts.Retention != nil || opts.LegalHold) && !b.isLockSimulated() {
		return storage.ObjectInfo{}, storage.Rejectf("bucket %s has no object lock", b.name)
	}
	tmp, m, err := writeTemp(path, key, body, opts)
	if tmp != "" {
		defer func() { _ = os.Remove(tmp) }()
	}
	if err != nil {
		return storage.ObjectInfo{}, err
	}
	b.backend.mu.Lock()
	defer b.backend.mu.Unlock()
	if old, readErr := b.readMeta(path, key); readErr == nil {
		if opts.IfAbsent {
			return storage.ObjectInfo{}, storage.Existsf("%s", key)
		}
		if isLocked(old) {
			return storage.ObjectInfo{}, storage.Lockedf("%s", key)
		}
	}
	if err = writeMeta(path, m); err != nil {
		return storage.ObjectInfo{}, storage.Rejectf("put %s: %v", key, err)
	}
	if err = os.Rename(tmp, path); err != nil {
		_ = os.Remove(path + metaSuffix)
		return storage.ObjectInfo{}, storage.Rejectf("put %s: %v", key, err)
	}
	return m.toInfo(key), nil
}

// writeTemp copies body to a temporary file beside path and answers its name and the object's metadata.
func writeTemp(path, key string, body io.Reader, opts storage.PutOptions) (string, meta, error) {
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return "", meta{}, storage.Rejectf("put %s: %v", key, err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), tempPrefix)
	if err != nil {
		return "", meta{}, storage.Rejectf("put %s: %v", key, err)
	}
	hash := md5.New()
	size, err := io.Copy(io.MultiWriter(tmp, hash), body)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	m := meta{
		ContentType: opts.ContentType, Size: size, ETag: hex.EncodeToString(hash.Sum(nil)),
		ModifiedAt: time.Now().UTC(), Metadata: opts.Metadata, LegalHold: opts.LegalHold,
	}
	if opts.Retention != nil {
		m.RetainUntil = opts.Retention.Until.UTC()
	}
	return tmp.Name(), m, err
}

func writeMeta(path string, m meta) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := path + metaSuffix + ".tmp"
	if err = os.WriteFile(tmp, raw, fileMode); err != nil {
		return err
	}
	return os.Rename(tmp, path+metaSuffix)
}

func (b *bucket) Open(_ context.Context, key string, opts storage.OpenOptions) (io.ReadCloser, storage.ObjectInfo, error) {
	if err := b.checkRoot(); err != nil {
		return nil, storage.ObjectInfo{}, err
	}
	path, err := b.buildPath(key)
	if err != nil {
		return nil, storage.ObjectInfo{}, err
	}
	b.backend.mu.Lock()
	defer b.backend.mu.Unlock()
	m, err := b.readMeta(path, key)
	if err != nil {
		return nil, storage.ObjectInfo{}, err
	}
	if opts.Offset > 0 && opts.Offset >= m.Size {
		return nil, storage.ObjectInfo{}, storage.Rejectf("offset %d is past the end of %s", opts.Offset, key)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, storage.ObjectInfo{}, storage.NotFoundf("%s", key)
	}
	length := m.Size - opts.Offset
	if opts.Length > 0 {
		length = min(length, opts.Length)
	}
	return readCloser{Reader: io.NewSectionReader(f, opts.Offset, length), Closer: f}, m.toInfo(key), nil
}

type readCloser struct {
	io.Reader
	io.Closer
}

func (b *bucket) Stat(_ context.Context, key string) (storage.ObjectInfo, error) {
	if err := b.checkRoot(); err != nil {
		return storage.ObjectInfo{}, err
	}
	path, err := b.buildPath(key)
	if err != nil {
		return storage.ObjectInfo{}, err
	}
	b.backend.mu.Lock()
	defer b.backend.mu.Unlock()
	m, err := b.readMeta(path, key)
	if err != nil {
		return storage.ObjectInfo{}, err
	}
	return m.toInfo(key), nil
}

func (b *bucket) Delete(_ context.Context, key string) error {
	if err := b.checkRoot(); err != nil {
		return err
	}
	path, err := b.buildPath(key)
	if err != nil {
		return err
	}
	b.backend.mu.Lock()
	defer b.backend.mu.Unlock()
	m, err := b.readMeta(path, key)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if isLocked(m) {
		return storage.Lockedf("%s", key)
	}
	if err = os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return storage.Rejectf("delete %s: %v", key, err)
	}
	if err = os.Remove(path + metaSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return storage.Rejectf("delete %s: %v", key, err)
	}
	return nil
}

func (b *bucket) List(_ context.Context, prefix, cursor string, limit int) (storage.ListPage, error) {
	if err := b.checkRoot(); err != nil {
		return storage.ListPage{}, err
	}
	var keys []string
	err := filepath.WalkDir(b.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, metaSuffix) {
			return err
		}
		rel, err := filepath.Rel(b.root, strings.TrimSuffix(path, metaSuffix))
		if err != nil {
			return err
		}
		if key := filepath.ToSlash(rel); strings.HasPrefix(key, prefix) && key > cursor {
			keys = append(keys, key)
		}
		return nil
	})
	if err != nil {
		return storage.ListPage{}, storage.Rejectf("list %s: %v", prefix, err)
	}
	slices.Sort(keys)
	page := storage.ListPage{}
	for i, key := range keys {
		if i == limit {
			page.Cursor = keys[i-1]
			break
		}
		m, err := b.readMeta(filepath.Join(b.root, filepath.FromSlash(key)), key)
		if err != nil {
			continue
		}
		page.Objects = append(page.Objects, storage.ObjectInfo{Key: key, Size: m.Size, ETag: m.ETag, ModifiedAt: m.ModifiedAt})
	}
	return page, nil
}

func (b *bucket) SignGetURL(context.Context, string, time.Duration, storage.SignOptions) (string, error) {
	return "", storage.Rejectf("localfs serves no URL")
}

func (b *bucket) SignPutURL(context.Context, string, time.Duration, storage.SignOptions) (string, error) {
	return "", storage.Rejectf("localfs serves no URL")
}

func (b *bucket) SetLegalHold(_ context.Context, key string, on bool) error {
	if err := b.checkRoot(); err != nil {
		return err
	}
	if !b.isLockSimulated() {
		return storage.Rejectf("bucket %s has no object lock", b.name)
	}
	path, err := b.buildPath(key)
	if err != nil {
		return err
	}
	b.backend.mu.Lock()
	defer b.backend.mu.Unlock()
	m, err := b.readMeta(path, key)
	if err != nil {
		return err
	}
	m.LegalHold = on
	if err = writeMeta(path, m); err != nil {
		return storage.Rejectf("legal hold %s: %v", key, err)
	}
	return nil
}

// CheckBucket refuses Lock always and Encryption always: localfs is neither WORM nor encrypted at rest.
func (b *bucket) CheckBucket(_ context.Context, req storage.BucketRequirements) error {
	if err := b.checkRoot(); err != nil {
		return err
	}
	if req.Lock {
		return storage.Rejectf("localfs is not WORM: bucket %s cannot hold an archive", b.name)
	}
	if req.Encryption {
		return storage.Rejectf("localfs does not encrypt bucket %s at rest", b.name)
	}
	return nil
}

func isLocked(m meta) bool {
	return m.LegalHold || m.RetainUntil.After(time.Now())
}
