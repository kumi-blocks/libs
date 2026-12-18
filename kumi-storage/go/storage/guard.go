package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
	"maps"
	"time"
)

// guardedBucket is the layer every backend sits under: the same validation, digest and metadata rules everywhere.
type guardedBucket struct {
	inner             Bucket
	requireEncryption bool
}

func (g *guardedBucket) Put(ctx context.Context, key string, body io.Reader, opts PutOptions) (ObjectInfo, error) {
	if err := ValidateKey(key); err != nil {
		return ObjectInfo{}, err
	}
	if err := validatePutOptions(opts, time.Now()); err != nil {
		return ObjectInfo{}, err
	}
	opts.Metadata = maps.Clone(opts.Metadata)
	if opts.SHA256 != "" {
		if opts.Metadata == nil {
			opts.Metadata = map[string]string{}
		}
		opts.Metadata[MetadataSHA256] = opts.SHA256
	}
	counted := newDigestReader(body, opts.Size, opts.SHA256)
	info, err := g.inner.Put(ctx, key, counted, opts)
	if counted.err != nil {
		if err == nil {
			_ = g.inner.Delete(context.WithoutCancel(ctx), key)
		}
		return ObjectInfo{}, counted.err
	}
	if err != nil {
		return ObjectInfo{}, err
	}
	info.Key = key
	if info.SHA256 == "" {
		info.SHA256 = counted.sum()
	}
	if info.Size == 0 {
		info.Size = counted.count
	}
	return info, nil
}

func (g *guardedBucket) Open(ctx context.Context, key string, opts OpenOptions) (io.ReadCloser, ObjectInfo, error) {
	if err := ValidateKey(key); err != nil {
		return nil, ObjectInfo{}, err
	}
	if err := validateOpenOptions(opts); err != nil {
		return nil, ObjectInfo{}, err
	}
	body, info, err := g.inner.Open(ctx, key, opts)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	if opts.Offset == 0 && opts.Length == 0 && info.SHA256 != "" {
		body = &verifyingReadCloser{ReadCloser: body, digest: newDigestReader(body, info.Size, info.SHA256)}
	}
	return body, info, nil
}

func (g *guardedBucket) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	if err := ValidateKey(key); err != nil {
		return ObjectInfo{}, err
	}
	return g.inner.Stat(ctx, key)
}

func (g *guardedBucket) Delete(ctx context.Context, key string) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	return g.inner.Delete(ctx, key)
}

func (g *guardedBucket) List(ctx context.Context, prefix, cursor string, limit int) (ListPage, error) {
	if err := ValidatePrefix(prefix); err != nil {
		return ListPage{}, err
	}
	limit, err := validateLimit(limit)
	if err != nil {
		return ListPage{}, err
	}
	return g.inner.List(ctx, prefix, cursor, limit)
}

func (g *guardedBucket) SignGetURL(ctx context.Context, key string, ttl time.Duration, opts SignOptions) (string, error) {
	if err := ValidateKey(key); err != nil {
		return "", err
	}
	if err := validateTTL(ttl); err != nil {
		return "", err
	}
	return g.inner.SignGetURL(ctx, key, ttl, opts)
}

func (g *guardedBucket) SignPutURL(ctx context.Context, key string, ttl time.Duration, opts SignOptions) (string, error) {
	if err := ValidateKey(key); err != nil {
		return "", err
	}
	if err := validateTTL(ttl); err != nil {
		return "", err
	}
	return g.inner.SignPutURL(ctx, key, ttl, opts)
}

func (g *guardedBucket) SetLegalHold(ctx context.Context, key string, on bool) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	return g.inner.SetLegalHold(ctx, key, on)
}

// CheckBucket skips the encryption check when STORAGE_REQUIRE_ENCRYPTION is false (a local MinIO without KMS).
func (g *guardedBucket) CheckBucket(ctx context.Context, req BucketRequirements) error {
	req.Encryption = req.Encryption && g.requireEncryption
	return g.inner.CheckBucket(ctx, req)
}

// digestReader counts and hashes what passes through it. When the expected length or digest does not hold it fails
// the read that reaches the end, before the provider can commit the object.
type digestReader struct {
	r      io.Reader
	size   int64
	want   string
	count  int64
	hash   hash.Hash
	err    error
	closed bool
}

func newDigestReader(r io.Reader, size int64, want string) *digestReader {
	return &digestReader{r: r, size: size, want: want, hash: sha256.New()}
}

func (d *digestReader) Read(p []byte) (int, error) {
	if d.err != nil {
		return 0, d.err
	}
	if d.closed {
		return 0, io.EOF
	}
	n, err := d.r.Read(p)
	d.count += int64(n)
	d.hash.Write(p[:n])
	if d.size >= 0 && d.count > d.size {
		d.err = Rejectf("body is longer than the size %d", d.size)
		return n, d.err
	}
	if err == io.EOF || (d.size >= 0 && d.count == d.size) {
		d.closed = true
		if d.err = d.checkEnd(); d.err != nil {
			return n, d.err
		}
		if err == nil && n == 0 {
			return 0, io.EOF
		}
		return n, err
	}
	if err != nil {
		d.err = err
	}
	return n, err
}

func (d *digestReader) checkEnd() error {
	if d.size >= 0 && d.count != d.size {
		return Rejectf("body has %d bytes, the size says %d", d.count, d.size)
	}
	if d.want != "" && d.sum() != d.want {
		return Rejectf("body sha256 %s differs from %s", d.sum(), d.want)
	}
	return nil
}

func (d *digestReader) sum() string {
	return hex.EncodeToString(d.hash.Sum(nil))
}

type verifyingReadCloser struct {
	io.ReadCloser
	digest *digestReader
}

func (v *verifyingReadCloser) Read(p []byte) (int, error) {
	return v.digest.Read(p)
}
