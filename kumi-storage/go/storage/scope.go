package storage

import (
	"context"
	"io"
	"maps"
	"strings"
	"time"
)

// ScopeToTenant answers a Bucket that keeps every key under <tenantID>/, lists only that prefix and tags each object
// with kumi-tenant. Services only use scoped buckets; the raw bucket is for maintenance jobs.
func ScopeToTenant(b Bucket, tenantID string) (Bucket, error) {
	if err := ValidateSegment(tenantID); err != nil {
		return nil, err
	}
	return &prefixedBucket{inner: b, prefix: tenantID + "/", metadata: map[string]string{MetadataTenant: tenantID}}, nil
}

// MarkClass tags each object written through b with kumi-class, the use the bucket serves (kiroku-archive,
// kiroku-exports).
func MarkClass(b Bucket, class string) (Bucket, error) {
	if err := ValidateSegment(class); err != nil {
		return nil, err
	}
	return &prefixedBucket{inner: b, metadata: map[string]string{MetadataClass: class}}, nil
}

type prefixedBucket struct {
	inner    Bucket
	prefix   string
	metadata map[string]string
}

func (p *prefixedBucket) buildKey(key string) (string, error) {
	if err := ValidateKey(key); err != nil {
		return "", err
	}
	return p.prefix + key, nil
}

func (p *prefixedBucket) trimInfo(info ObjectInfo) ObjectInfo {
	info.Key = strings.TrimPrefix(info.Key, p.prefix)
	return info
}

func (p *prefixedBucket) Put(ctx context.Context, key string, body io.Reader, opts PutOptions) (ObjectInfo, error) {
	full, err := p.buildKey(key)
	if err != nil {
		return ObjectInfo{}, err
	}
	merged := maps.Clone(opts.Metadata)
	if merged == nil {
		merged = map[string]string{}
	}
	maps.Copy(merged, p.metadata)
	opts.Metadata = merged
	info, err := p.inner.Put(ctx, full, body, opts)
	return p.trimInfo(info), err
}

func (p *prefixedBucket) Open(ctx context.Context, key string, opts OpenOptions) (io.ReadCloser, ObjectInfo, error) {
	full, err := p.buildKey(key)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	body, info, err := p.inner.Open(ctx, full, opts)
	return body, p.trimInfo(info), err
}

func (p *prefixedBucket) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	full, err := p.buildKey(key)
	if err != nil {
		return ObjectInfo{}, err
	}
	info, err := p.inner.Stat(ctx, full)
	return p.trimInfo(info), err
}

func (p *prefixedBucket) Delete(ctx context.Context, key string) error {
	full, err := p.buildKey(key)
	if err != nil {
		return err
	}
	return p.inner.Delete(ctx, full)
}

func (p *prefixedBucket) List(ctx context.Context, prefix, cursor string, limit int) (ListPage, error) {
	if err := ValidatePrefix(prefix); err != nil {
		return ListPage{}, err
	}
	page, err := p.inner.List(ctx, p.prefix+prefix, cursor, limit)
	for i := range page.Objects {
		page.Objects[i] = p.trimInfo(page.Objects[i])
	}
	return page, err
}

func (p *prefixedBucket) SignGetURL(ctx context.Context, key string, ttl time.Duration, opts SignOptions) (string, error) {
	full, err := p.buildKey(key)
	if err != nil {
		return "", err
	}
	return p.inner.SignGetURL(ctx, full, ttl, opts)
}

func (p *prefixedBucket) SignPutURL(ctx context.Context, key string, ttl time.Duration, opts SignOptions) (string, error) {
	full, err := p.buildKey(key)
	if err != nil {
		return "", err
	}
	return p.inner.SignPutURL(ctx, full, ttl, opts)
}

func (p *prefixedBucket) SetLegalHold(ctx context.Context, key string, on bool) error {
	full, err := p.buildKey(key)
	if err != nil {
		return err
	}
	return p.inner.SetLegalHold(ctx, full, on)
}

func (p *prefixedBucket) CheckBucket(ctx context.Context, req BucketRequirements) error {
	return p.inner.CheckBucket(ctx, req)
}
