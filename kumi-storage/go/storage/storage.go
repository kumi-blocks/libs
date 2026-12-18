package storage

import (
	"context"
	"io"
	"time"
)

const (
	// UnknownSize uploads in parts without knowing the length up front.
	UnknownSize int64 = -1
	// MaxSignTTL is the longest signed URL every provider accepts (S3 caps SigV4 at 7 days).
	MaxSignTTL = 7 * 24 * time.Hour
	// MaxListLimit is the largest page List answers; 0 asks for it.
	MaxListLimit = 1000

	MetadataTenant = "kumi-tenant"
	MetadataClass  = "kumi-class"
	MetadataSHA256 = "kumi-sha256"
)

// Retention is always compliance mode: nobody, the account owner included, deletes the object before Until.
type Retention struct {
	Until time.Time
}

type PutOptions struct {
	ContentType string
	// Size is the exact length of body, or UnknownSize.
	Size int64
	// SHA256 is the hex digest of body. The upload fails with ErrRejected when the bytes do not match, and the
	// digest is kept as kumi-sha256.
	SHA256   string
	Metadata map[string]string
	// IfAbsent fails with ErrExists when the key already holds an object.
	IfAbsent  bool
	Retention *Retention
	LegalHold bool
}

// OpenOptions reads Length bytes from Offset; a zero Length reads to the end.
type OpenOptions struct {
	Offset int64
	Length int64
}

type ObjectInfo struct {
	Key         string
	Size        int64
	ContentType string
	ETag        string
	VersionID   string
	ModifiedAt  time.Time
	SHA256      string
	Metadata    map[string]string
	RetainUntil time.Time
	LegalHold   bool
}

// ListPage holds at most the asked limit of objects in key order; an empty Cursor means the listing is over.
// Listed objects carry Key, Size, ETag and ModifiedAt only.
type ListPage struct {
	Objects []ObjectInfo
	Cursor  string
}

type SignOptions struct {
	// ContentType is the type a signed PUT must send, or the type a signed GET answers with.
	ContentType string
}

type BucketRequirements struct {
	Lock       bool
	Encryption bool
}

type Bucket interface {
	Put(ctx context.Context, key string, body io.Reader, opts PutOptions) (ObjectInfo, error)
	Open(ctx context.Context, key string, opts OpenOptions) (io.ReadCloser, ObjectInfo, error)
	Stat(ctx context.Context, key string) (ObjectInfo, error)
	// Delete removes every version of key, never leaving only a delete marker. A missing key is not an error.
	Delete(ctx context.Context, key string) error
	List(ctx context.Context, prefix, cursor string, limit int) (ListPage, error)
	SignGetURL(ctx context.Context, key string, ttl time.Duration, opts SignOptions) (string, error)
	SignPutURL(ctx context.Context, key string, ttl time.Duration, opts SignOptions) (string, error)
	SetLegalHold(ctx context.Context, key string, on bool) error
	CheckBucket(ctx context.Context, req BucketRequirements) error
}

// Backend is what a provider module implements; services reach it only through a Client.
type Backend interface {
	Name() string
	OpenBucket(ctx context.Context, name string) (Bucket, error)
}

type Factory interface {
	Name() string
	Open(ctx context.Context, cfg Config) (Backend, error)
}

// Client validates every key, option and digest before the backend sees them, whatever the provider.
type Client struct {
	backend           Backend
	requireEncryption bool
}

func NewClient(backend Backend, cfg Config) *Client {
	return &Client{backend: backend, requireEncryption: cfg.RequireEncryption}
}

func Open(ctx context.Context, cfg Config, factories ...Factory) (*Client, error) {
	for _, f := range factories {
		if f.Name() == cfg.Provider {
			backend, err := f.Open(ctx, cfg)
			if err != nil {
				return nil, err
			}
			return NewClient(backend, cfg), nil
		}
	}
	return nil, Rejectf("no factory for STORAGE_PROVIDER %q", cfg.Provider)
}

func (c *Client) Provider() string { return c.backend.Name() }

func (c *Client) OpenBucket(ctx context.Context, name string) (Bucket, error) {
	if err := ValidateBucketName(name); err != nil {
		return nil, err
	}
	b, err := c.backend.OpenBucket(ctx, name)
	if err != nil {
		return nil, err
	}
	return &guardedBucket{inner: b, requireEncryption: c.requireEncryption}, nil
}
