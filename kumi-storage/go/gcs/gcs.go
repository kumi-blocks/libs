package gcs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	gstorage "cloud.google.com/go/storage"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
)

const (
	ProviderName = "gcs"
	// chunkSize is what a resumable upload holds in memory; a smaller body goes in one request.
	chunkSize     = 8 << 20
	maxAttempts   = 3
	retentionMode = "Locked"
	bucketLockOn  = "Enabled"
)

type Factory struct{}

func (Factory) Name() string { return ProviderName }

func (Factory) Open(ctx context.Context, cfg storage.Config) (storage.Backend, error) {
	return New(ctx, cfg.GCS)
}

// Backend is Google Cloud Storage. Archives need a bucket with object retention enabled.
type Backend struct {
	client *gstorage.Client
}

// New uses Application Default Credentials (workload identity) unless Endpoint names an emulator, which runs
// without authentication.
func New(ctx context.Context, cfg storage.GCSConfig) (*Backend, error) {
	var opts []option.ClientOption
	if cfg.Endpoint != "" {
		opts = append(opts, option.WithEndpoint(cfg.Endpoint), option.WithoutAuthentication(), gstorage.WithJSONReads())
	}
	client, err := gstorage.NewClient(ctx, opts...)
	if err != nil {
		return nil, storage.Rejectf("gcs client: %v", err)
	}
	client.SetRetry(gstorage.WithMaxAttempts(maxAttempts))
	return &Backend{client: client}, nil
}

func (b *Backend) Name() string { return ProviderName }

func (b *Backend) OpenBucket(_ context.Context, name string) (storage.Bucket, error) {
	return &bucket{handle: b.client.Bucket(name), name: name}, nil
}

type bucket struct {
	handle *gstorage.BucketHandle
	name   string
}

func (b *bucket) Put(ctx context.Context, key string, body io.Reader, opts storage.PutOptions) (storage.ObjectInfo, error) {
	obj := b.handle.Object(key)
	if opts.IfAbsent {
		obj = obj.If(gstorage.Conditions{DoesNotExist: true})
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w := obj.NewWriter(ctx)
	w.ContentType = opts.ContentType
	w.Metadata = opts.Metadata
	w.ChunkSize = chunkSize
	if opts.Size >= 0 && opts.Size < chunkSize {
		w.ChunkSize = 0
	}
	if opts.Retention != nil {
		w.Retention = &gstorage.ObjectRetention{Mode: retentionMode, RetainUntil: opts.Retention.Until.UTC()}
	}
	w.TemporaryHold = opts.LegalHold
	if _, err := io.Copy(w, body); err != nil {
		cancel()
		_ = w.Close()
		if errors.Is(err, storage.ErrRejected) {
			return storage.ObjectInfo{}, err
		}
		return storage.ObjectInfo{}, b.mapError(ctx, "put", key, err)
	}
	if err := w.Close(); err != nil {
		return storage.ObjectInfo{}, b.mapError(ctx, "put", key, err)
	}
	return toObjectInfo(w.Attrs()), nil
}

func (b *bucket) Open(ctx context.Context, key string, opts storage.OpenOptions) (io.ReadCloser, storage.ObjectInfo, error) {
	attrs, err := b.handle.Object(key).Attrs(ctx)
	if err != nil {
		return nil, storage.ObjectInfo{}, b.mapError(ctx, "open", key, err)
	}
	if opts.Offset > 0 && opts.Offset >= attrs.Size {
		return nil, storage.ObjectInfo{}, storage.Rejectf("offset %d is past the end of %s", opts.Offset, key)
	}
	length := int64(-1)
	if opts.Length > 0 {
		length = min(opts.Length, attrs.Size-opts.Offset)
	}
	r, err := b.handle.Object(key).Generation(attrs.Generation).NewRangeReader(ctx, opts.Offset, length)
	if err != nil {
		return nil, storage.ObjectInfo{}, b.mapError(ctx, "open", key, err)
	}
	return r, toObjectInfo(attrs), nil
}

func (b *bucket) Stat(ctx context.Context, key string) (storage.ObjectInfo, error) {
	attrs, err := b.handle.Object(key).Attrs(ctx)
	if err != nil {
		return storage.ObjectInfo{}, b.mapError(ctx, "stat", key, err)
	}
	return toObjectInfo(attrs), nil
}

func toObjectInfo(attrs *gstorage.ObjectAttrs) storage.ObjectInfo {
	if attrs == nil {
		return storage.ObjectInfo{}
	}
	metadata := attrs.Metadata
	if metadata == nil {
		metadata = map[string]string{}
	}
	info := storage.ObjectInfo{
		Key: attrs.Name, Size: attrs.Size, ContentType: attrs.ContentType, ETag: attrs.Etag,
		VersionID: fmt.Sprint(attrs.Generation), ModifiedAt: attrs.Updated, SHA256: metadata[storage.MetadataSHA256],
		Metadata: metadata, LegalHold: attrs.TemporaryHold,
	}
	if attrs.Retention != nil {
		info.RetainUntil = attrs.Retention.RetainUntil
	}
	return info
}

// Delete removes the live generation, then any noncurrent one a versioned bucket keeps.
func (b *bucket) Delete(ctx context.Context, key string) error {
	obj := b.handle.Object(key)
	if err := obj.Delete(ctx); err != nil && !errors.Is(err, gstorage.ErrObjectNotExist) {
		return b.mapDeleteError(ctx, key, obj, err)
	}
	it := b.handle.Objects(ctx, &gstorage.Query{Prefix: key, Versions: true})
	for {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			return nil
		}
		if err != nil {
			return b.mapError(ctx, "delete", key, err)
		}
		if attrs.Name != key {
			continue
		}
		version := obj.Generation(attrs.Generation)
		if err = version.Delete(ctx); err != nil && !errors.Is(err, gstorage.ErrObjectNotExist) {
			return b.mapDeleteError(ctx, key, version, err)
		}
	}
}

// mapDeleteError reads the object to tell a hold or a running retention from a missing permission: both are 403.
func (b *bucket) mapDeleteError(ctx context.Context, key string, obj *gstorage.ObjectHandle, err error) error {
	var apiErr *googleapi.Error
	if errors.As(err, &apiErr) && apiErr.Code == http.StatusForbidden {
		if attrs, attrsErr := obj.Attrs(ctx); attrsErr == nil {
			if info := toObjectInfo(attrs); info.LegalHold || attrs.EventBasedHold || info.RetainUntil.After(time.Now()) {
				return storage.Lockedf("delete %s: %v", key, err)
			}
		}
	}
	return b.mapError(ctx, "delete", key, err)
}

func (b *bucket) List(ctx context.Context, prefix, cursor string, limit int) (storage.ListPage, error) {
	query := &gstorage.Query{Prefix: prefix}
	if err := query.SetAttrSelection([]string{"Name", "Size", "Etag", "Updated"}); err != nil {
		return storage.ListPage{}, storage.Rejectf("list %s: %v", prefix, err)
	}
	var objects []*gstorage.ObjectAttrs
	next, err := iterator.NewPager(b.handle.Objects(ctx, query), limit, cursor).NextPage(&objects)
	if err != nil {
		return storage.ListPage{}, b.mapError(ctx, "list", prefix, err)
	}
	page := storage.ListPage{Cursor: next}
	for _, o := range objects {
		page.Objects = append(page.Objects, storage.ObjectInfo{Key: o.Name, Size: o.Size, ETag: o.Etag, ModifiedAt: o.Updated})
	}
	return page, nil
}

func (b *bucket) SignGetURL(_ context.Context, key string, ttl time.Duration, opts storage.SignOptions) (string, error) {
	return b.signURL(key, ttl, http.MethodGet, opts.ContentType)
}

func (b *bucket) SignPutURL(_ context.Context, key string, ttl time.Duration, opts storage.SignOptions) (string, error) {
	return b.signURL(key, ttl, http.MethodPut, opts.ContentType)
}

// signURL signs with V4. The client finds the signer itself: a service account key in the credentials, or the
// IAM signBlob of the attached service account under workload identity, which needs iam.serviceAccountTokenCreator.
func (b *bucket) signURL(key string, ttl time.Duration, method, contentType string) (string, error) {
	opts := &gstorage.SignedURLOptions{Scheme: gstorage.SigningSchemeV4, Method: method, Expires: time.Now().Add(ttl)}
	if method == http.MethodPut {
		opts.ContentType = contentType
	} else if contentType != "" {
		opts.QueryParameters = map[string][]string{"response-content-type": {contentType}}
	}
	u, err := b.handle.SignedURL(key, opts)
	if err != nil {
		return "", storage.Rejectf("sign %s: %v", key, err)
	}
	return u, nil
}

func (b *bucket) SetLegalHold(ctx context.Context, key string, on bool) error {
	if _, err := b.handle.Object(key).Update(ctx, gstorage.ObjectAttrsToUpdate{TemporaryHold: on}); err != nil {
		return b.mapError(ctx, "legal hold", key, err)
	}
	return nil
}

// CheckBucket reads the bucket's object retention mode. Google Cloud Storage always encrypts at rest, so Encryption
// always holds; a CMEK is the bucket's setting.
func (b *bucket) CheckBucket(ctx context.Context, req storage.BucketRequirements) error {
	attrs, err := b.handle.Attrs(ctx)
	if err != nil {
		return b.mapError(ctx, "check bucket", b.name, err)
	}
	if req.Lock && attrs.ObjectRetentionMode != bucketLockOn {
		return storage.Rejectf("bucket %s has no object retention", b.name)
	}
	return nil
}

// mapError turns network failures, throttling and 5xx into ErrUnavailable, a missing object or bucket into
// ErrNotFound, a failed ifGenerationMatch=0 into ErrExists and the rest into ErrRejected.
func (b *bucket) mapError(ctx context.Context, op, key string, err error) error {
	return fmt.Errorf("storage: %s %s: %v: %w", op, key, err, classifyError(ctx, err))
}

func classifyError(ctx context.Context, err error) error {
	if errors.Is(err, gstorage.ErrObjectNotExist) || errors.Is(err, gstorage.ErrBucketNotExist) {
		return storage.ErrNotFound
	}
	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) {
		if ctx.Err() != nil || !errors.Is(err, storage.ErrRejected) {
			return storage.ErrUnavailable
		}
		return storage.ErrRejected
	}
	switch {
	case apiErr.Code == http.StatusTooManyRequests || apiErr.Code >= http.StatusInternalServerError:
		return storage.ErrUnavailable
	case apiErr.Code == http.StatusNotFound:
		return storage.ErrNotFound
	case apiErr.Code == http.StatusPreconditionFailed:
		return storage.ErrExists
	default:
		return storage.ErrRejected
	}
}
