package s3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/encrypt"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
)

const (
	ProviderName = "s3"
	awsEndpoint  = "s3.amazonaws.com"
	// partSize is S3's smallest part: an upload of unknown size holds one part in memory at a time.
	partSize   = 5 << 20
	maxRetries = 3

	headerRetainUntil = "X-Amz-Object-Lock-Retain-Until-Date"
	headerLegalHold   = "X-Amz-Object-Lock-Legal-Hold"
	lockEnabled       = "Enabled"
)

type Factory struct{}

func (Factory) Name() string { return ProviderName }

func (Factory) Open(_ context.Context, cfg storage.Config) (storage.Backend, error) {
	return New(cfg.S3)
}

// Backend is AWS S3, MinIO or Ceph RGW through minio-go.
type Backend struct {
	client *minio.Client
	sse    encrypt.ServerSide
}

func New(cfg storage.S3Config) (*Backend, error) {
	endpoint, secure, err := parseEndpoint(cfg)
	if err != nil {
		return nil, err
	}
	lookup := minio.BucketLookupAuto
	if cfg.PathStyle {
		lookup = minio.BucketLookupPath
	}
	client, err := minio.New(endpoint, &minio.Options{
		Creds: buildCredentials(cfg), Secure: secure, Region: cfg.Region, BucketLookup: lookup, MaxRetries: maxRetries,
	})
	if err != nil {
		return nil, storage.Rejectf("s3 client: %v", err)
	}
	b := &Backend{client: client}
	switch cfg.SSE {
	case storage.SSES3:
		b.sse = encrypt.NewSSE()
	case storage.SSEKMS:
		if b.sse, err = encrypt.NewSSEKMS(cfg.KMSKeyID, nil); err != nil {
			return nil, storage.Rejectf("STORAGE_S3_KMS_KEY_ID: %v", err)
		}
	}
	return b, nil
}

// parseEndpoint accepts host[:port] or a URL, whose scheme then decides Secure.
func parseEndpoint(cfg storage.S3Config) (string, bool, error) {
	if cfg.Endpoint == "" {
		return awsEndpoint, true, nil
	}
	if !strings.Contains(cfg.Endpoint, "://") {
		return cfg.Endpoint, cfg.Secure, nil
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Host == "" || (u.Path != "" && u.Path != "/") || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false, storage.Rejectf("STORAGE_S3_ENDPOINT %q is not host:port nor an http(s) URL without a path", cfg.Endpoint)
	}
	return u.Host, u.Scheme == "https", nil
}

// buildCredentials uses the static key of MinIO or Ceph when there is one; otherwise the AWS chain: environment,
// shared file, then IAM (IRSA web identity, ECS task role, EC2 instance profile).
func buildCredentials(cfg storage.S3Config) *credentials.Credentials {
	if cfg.AccessKey != "" {
		return credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, "")
	}
	return credentials.NewChainCredentials([]credentials.Provider{
		&credentials.EnvAWS{},
		&credentials.FileAWSCredentials{},
		&credentials.IAM{Client: &http.Client{Transport: http.DefaultTransport}},
	})
}

func (b *Backend) Name() string { return ProviderName }

func (b *Backend) OpenBucket(_ context.Context, name string) (storage.Bucket, error) {
	return &bucket{client: b.client, sse: b.sse, name: name}, nil
}

type bucket struct {
	client *minio.Client
	sse    encrypt.ServerSide
	name   string
}

func (b *bucket) Put(ctx context.Context, key string, body io.Reader, opts storage.PutOptions) (storage.ObjectInfo, error) {
	put := minio.PutObjectOptions{
		ContentType: opts.ContentType, UserMetadata: opts.Metadata, ServerSideEncryption: b.sse,
		PartSize: partSize, SendContentMd5: true,
	}
	if opts.IfAbsent {
		put.SetMatchETagExcept("*")
	}
	if opts.Retention != nil {
		put.Mode = minio.Compliance
		put.RetainUntilDate = opts.Retention.Until.UTC()
	}
	if opts.LegalHold {
		put.LegalHold = minio.LegalHoldEnabled
	}
	uploaded, err := b.client.PutObject(ctx, b.name, key, body, opts.Size, put)
	if err != nil {
		return storage.ObjectInfo{}, b.mapError(ctx, "put", key, err)
	}
	info := storage.ObjectInfo{
		Key: key, Size: uploaded.Size, ContentType: opts.ContentType, ETag: uploaded.ETag, VersionID: uploaded.VersionID,
		ModifiedAt: uploaded.LastModified, SHA256: opts.Metadata[storage.MetadataSHA256], Metadata: opts.Metadata, LegalHold: opts.LegalHold,
	}
	if opts.Retention != nil {
		info.RetainUntil = opts.Retention.Until
	}
	return info, nil
}

func (b *bucket) Open(ctx context.Context, key string, opts storage.OpenOptions) (io.ReadCloser, storage.ObjectInfo, error) {
	get := minio.GetObjectOptions{}
	if opts.Offset > 0 || opts.Length > 0 {
		end := int64(0)
		if opts.Length > 0 {
			end = opts.Offset + opts.Length - 1
		}
		if err := get.SetRange(opts.Offset, end); err != nil {
			return nil, storage.ObjectInfo{}, storage.Rejectf("range of %s: %v", key, err)
		}
	}
	obj, err := b.client.GetObject(ctx, b.name, key, get)
	if err != nil {
		return nil, storage.ObjectInfo{}, b.mapError(ctx, "open", key, err)
	}
	stat, err := obj.Stat()
	if err != nil {
		_ = obj.Close()
		return nil, storage.ObjectInfo{}, b.mapError(ctx, "open", key, err)
	}
	info := toObjectInfo(stat)
	if opts.Offset > 0 || opts.Length > 0 {
		full, err := b.Stat(ctx, key)
		if err != nil {
			_ = obj.Close()
			return nil, storage.ObjectInfo{}, err
		}
		info = full
	}
	return obj, info, nil
}

func (b *bucket) Stat(ctx context.Context, key string) (storage.ObjectInfo, error) {
	stat, err := b.client.StatObject(ctx, b.name, key, minio.StatObjectOptions{})
	if err != nil {
		return storage.ObjectInfo{}, b.mapError(ctx, "stat", key, err)
	}
	return toObjectInfo(stat), nil
}

func toObjectInfo(stat minio.ObjectInfo) storage.ObjectInfo {
	metadata := make(map[string]string, len(stat.UserMetadata))
	for k, v := range stat.UserMetadata {
		metadata[strings.ToLower(k)] = v
	}
	info := storage.ObjectInfo{
		Key: stat.Key, Size: stat.Size, ContentType: stat.ContentType, ETag: stat.ETag, VersionID: stat.VersionID,
		ModifiedAt: stat.LastModified, SHA256: metadata[storage.MetadataSHA256], Metadata: metadata,
		LegalHold: stat.Metadata.Get(headerLegalHold) == string(minio.LegalHoldEnabled),
	}
	if until, err := time.Parse(time.RFC3339, stat.Metadata.Get(headerRetainUntil)); err == nil {
		info.RetainUntil = until
	}
	return info
}

// Delete removes every version and delete marker of key, the current one first, so a locked object fails before
// anything changes. In a bucket without versioning there is one version, the null one.
func (b *bucket) Delete(ctx context.Context, key string) error {
	versions, err := b.listVersions(ctx, key)
	if err != nil {
		return err
	}
	for _, versionID := range versions {
		err := b.client.RemoveObject(ctx, b.name, key, minio.RemoveObjectOptions{VersionID: versionID})
		if err != nil && minio.ToErrorResponse(err).Code != "NoSuchVersion" {
			return b.mapDeleteError(ctx, key, versionID, err)
		}
	}
	return nil
}

func (b *bucket) listVersions(ctx context.Context, key string) ([]string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var current, older []string
	for obj := range b.client.ListObjects(ctx, b.name, minio.ListObjectsOptions{Prefix: key, WithVersions: true, Recursive: true}) {
		if obj.Err != nil {
			return nil, b.mapError(ctx, "delete", key, obj.Err)
		}
		if obj.Key != key {
			continue
		}
		if obj.IsLatest {
			current = append(current, obj.VersionID)
		} else {
			older = append(older, obj.VersionID)
		}
	}
	return append(current, older...), nil
}

// mapDeleteError tells a version under retention or legal hold from a credential without the permission: AWS answers
// AccessDenied to both, MinIO InvalidRequest to a locked version.
func (b *bucket) mapDeleteError(ctx context.Context, key, versionID string, err error) error {
	if code := minio.ToErrorResponse(err).Code; code != "AccessDenied" && code != "InvalidRequest" {
		return b.mapError(ctx, "delete", key, err)
	}
	if b.isVersionLocked(ctx, key, versionID) {
		return storage.Lockedf("delete %s: %v", key, err)
	}
	return storage.Rejectf("delete %s: %v", key, err)
}

func (b *bucket) isVersionLocked(ctx context.Context, key, versionID string) bool {
	hold, err := b.client.GetObjectLegalHold(ctx, b.name, key, minio.GetObjectLegalHoldOptions{VersionID: versionID})
	if err == nil && hold != nil && *hold == minio.LegalHoldEnabled {
		return true
	}
	_, until, err := b.client.GetObjectRetention(ctx, b.name, key, versionID)
	return err == nil && until != nil && until.After(time.Now())
}

func (b *bucket) List(ctx context.Context, prefix, cursor string, limit int) (storage.ListPage, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	page := storage.ListPage{}
	for obj := range b.client.ListObjects(ctx, b.name, minio.ListObjectsOptions{Prefix: prefix, StartAfter: cursor, Recursive: true, MaxKeys: limit + 1}) {
		if obj.Err != nil {
			return storage.ListPage{}, b.mapError(ctx, "list", prefix, obj.Err)
		}
		if len(page.Objects) == limit {
			page.Cursor = page.Objects[limit-1].Key
			break
		}
		page.Objects = append(page.Objects, storage.ObjectInfo{Key: obj.Key, Size: obj.Size, ETag: obj.ETag, ModifiedAt: obj.LastModified})
	}
	return page, nil
}

func (b *bucket) SignGetURL(ctx context.Context, key string, ttl time.Duration, opts storage.SignOptions) (string, error) {
	params := url.Values{}
	if opts.ContentType != "" {
		params.Set("response-content-type", opts.ContentType)
	}
	u, err := b.client.PresignedGetObject(ctx, b.name, key, ttl, params)
	if err != nil {
		return "", b.mapError(ctx, "sign get", key, err)
	}
	return u.String(), nil
}

func (b *bucket) SignPutURL(ctx context.Context, key string, ttl time.Duration, opts storage.SignOptions) (string, error) {
	header := http.Header{}
	if opts.ContentType != "" {
		header.Set("Content-Type", opts.ContentType)
	}
	u, err := b.client.PresignHeader(ctx, http.MethodPut, b.name, key, ttl, nil, header)
	if err != nil {
		return "", b.mapError(ctx, "sign put", key, err)
	}
	return u.String(), nil
}

func (b *bucket) SetLegalHold(ctx context.Context, key string, on bool) error {
	status := minio.LegalHoldDisabled
	if on {
		status = minio.LegalHoldEnabled
	}
	stat, err := b.client.StatObject(ctx, b.name, key, minio.StatObjectOptions{})
	if err != nil {
		return b.mapError(ctx, "legal hold", key, err)
	}
	err = b.client.PutObjectLegalHold(ctx, b.name, key, minio.PutObjectLegalHoldOptions{VersionID: stat.VersionID, Status: &status})
	if err != nil {
		return b.mapError(ctx, "legal hold", key, err)
	}
	return nil
}

// CheckBucket reads the object lock configuration and the default encryption. A client that sends SSE on every put
// (STORAGE_S3_SSE) meets the encryption requirement without a bucket default.
func (b *bucket) CheckBucket(ctx context.Context, req storage.BucketRequirements) error {
	exists, err := b.client.BucketExists(ctx, b.name)
	if err != nil {
		return b.mapError(ctx, "check bucket", b.name, err)
	}
	if !exists {
		return storage.NotFoundf("bucket %s", b.name)
	}
	if req.Lock {
		enabled, _, _, _, err := b.client.GetObjectLockConfig(ctx, b.name)
		if err != nil && minio.ToErrorResponse(err).Code != "ObjectLockConfigurationNotFoundError" {
			return b.mapError(ctx, "check bucket", b.name, err)
		}
		if enabled != lockEnabled {
			return storage.Rejectf("bucket %s has no object lock", b.name)
		}
	}
	if req.Encryption && b.sse == nil {
		cfg, err := b.client.GetBucketEncryption(ctx, b.name)
		if err != nil && minio.ToErrorResponse(err).Code != "ServerSideEncryptionConfigurationNotFoundError" {
			return b.mapError(ctx, "check bucket", b.name, err)
		}
		if cfg == nil || len(cfg.Rules) == 0 {
			return storage.Rejectf("bucket %s has no default encryption and STORAGE_S3_SSE is not set", b.name)
		}
	}
	return nil
}

// mapError turns network failures, throttling and 5xx into ErrUnavailable, a missing key or bucket into ErrNotFound,
// a failed If-None-Match into ErrExists, a refused write over a locked version into ErrLocked and the rest into
// ErrRejected.
func (b *bucket) mapError(ctx context.Context, op, key string, err error) error {
	return fmt.Errorf("storage: %s %s: %v: %w", op, key, err, classifyError(ctx, err))
}

func classifyError(ctx context.Context, err error) error {
	resp := minio.ToErrorResponse(err)
	switch {
	case resp.StatusCode == 0 && (ctx.Err() != nil || isNetworkError(err)):
		return storage.ErrUnavailable
	case resp.Code == "SlowDown" || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError:
		return storage.ErrUnavailable
	case resp.Code == "NoSuchKey" || resp.Code == "NoSuchBucket" || resp.Code == "NoSuchVersion" || resp.StatusCode == http.StatusNotFound:
		return storage.ErrNotFound
	case resp.Code == "PreconditionFailed" || resp.StatusCode == http.StatusPreconditionFailed:
		return storage.ErrExists
	case strings.Contains(strings.ToLower(resp.Message), "worm"):
		return storage.ErrLocked
	default:
		return storage.ErrRejected
	}
}

func isNetworkError(err error) bool {
	var netErr net.Error
	var urlErr *url.Error
	return errors.As(err, &netErr) || errors.As(err, &urlErr) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, context.DeadlineExceeded)
}
