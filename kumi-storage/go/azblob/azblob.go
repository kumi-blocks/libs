package azblob

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/streaming"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blockblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/service"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
)

const (
	ProviderName = "azure"
	// blockSize is what one staged block holds in memory; a body that fits in one goes in a single Put Blob.
	blockSize  = 4 << 20
	maxRetries = 3
	// signSkew backdates a SAS start for clocks a little ahead of the service's.
	signSkew = 5 * time.Minute
)

type Factory struct{}

func (Factory) Name() string { return ProviderName }

func (Factory) Open(_ context.Context, cfg storage.Config) (storage.Backend, error) {
	return New(cfg.Azure)
}

// Backend is Azure Blob Storage. A container is a bucket; archives need a container with version-level immutability.
type Backend struct {
	client    *service.Client
	sharedKey *service.SharedKeyCredential
}

func New(cfg storage.AzureConfig) (*Backend, error) {
	if cfg.AccountURL == "" {
		return nil, storage.Rejectf("STORAGE_AZURE_ACCOUNT_URL is required with STORAGE_PROVIDER=azure")
	}
	accountURL := strings.TrimSuffix(cfg.AccountURL, "/") + "/"
	opts := &service.ClientOptions{ClientOptions: azcore.ClientOptions{Retry: policy.RetryOptions{MaxRetries: maxRetries}}}
	if cfg.AccountKey != "" {
		name, err := parseAccountName(accountURL)
		if err != nil {
			return nil, err
		}
		key, err := service.NewSharedKeyCredential(name, cfg.AccountKey)
		if err != nil {
			return nil, storage.Rejectf("STORAGE_AZURE_ACCOUNT_KEY: %v", err)
		}
		client, err := service.NewClientWithSharedKeyCredential(accountURL, key, opts)
		if err != nil {
			return nil, storage.Rejectf("azure client: %v", err)
		}
		return &Backend{client: client, sharedKey: key}, nil
	}
	cred, err := azidentity.NewDefaultAzureCredential(nil)
	if err != nil {
		return nil, storage.Rejectf("azure credential: %v", err)
	}
	client, err := service.NewClient(accountURL, cred, opts)
	if err != nil {
		return nil, storage.Rejectf("azure client: %v", err)
	}
	return &Backend{client: client}, nil
}

// parseAccountName reads the account from https://<account>.blob.core.windows.net or, for Azurite and other
// emulators, from the first path segment of http://host:port/<account>.
func parseAccountName(accountURL string) (string, error) {
	u, err := url.Parse(accountURL)
	if err != nil || u.Host == "" {
		return "", storage.Rejectf("STORAGE_AZURE_ACCOUNT_URL %q is not a URL", accountURL)
	}
	if segment := strings.Trim(u.Path, "/"); segment != "" {
		return strings.Split(segment, "/")[0], nil
	}
	if name, _, found := strings.Cut(u.Hostname(), "."); found {
		return name, nil
	}
	return "", storage.Rejectf("STORAGE_AZURE_ACCOUNT_URL %q names no account", accountURL)
}

func (b *Backend) Name() string { return ProviderName }

func (b *Backend) OpenBucket(_ context.Context, name string) (storage.Bucket, error) {
	return &bucket{backend: b, container: b.client.NewContainerClient(name), name: name}, nil
}

type bucket struct {
	backend   *Backend
	container *container.Client
	name      string
}

func (b *bucket) Put(ctx context.Context, key string, body io.Reader, opts storage.PutOptions) (storage.ObjectInfo, error) {
	client := b.container.NewBlockBlobClient(key)
	headers := &blob.HTTPHeaders{}
	if opts.ContentType != "" {
		headers.BlobContentType = to.Ptr(opts.ContentType)
	}
	var conditions *blob.AccessConditions
	if opts.IfAbsent {
		conditions = &blob.AccessConditions{ModifiedAccessConditions: &blob.ModifiedAccessConditions{IfNoneMatch: to.Ptr(azcore.ETagAny)}}
	}
	var mode *blob.ImmutabilityPolicySetting
	var until *time.Time
	if opts.Retention != nil {
		mode, until = to.Ptr(blob.ImmutabilityPolicySettingLocked), to.Ptr(opts.Retention.Until.UTC())
	}
	var hold *bool
	if opts.LegalHold {
		hold = to.Ptr(true)
	}
	first := make([]byte, blockSize)
	n, readErr := io.ReadFull(body, first)
	if readErr != nil && !errors.Is(readErr, io.ErrUnexpectedEOF) && !errors.Is(readErr, io.EOF) {
		return storage.ObjectInfo{}, readErr
	}
	var err error
	var etag *azcore.ETag
	var modified *time.Time
	var version *string
	size := int64(n)
	if readErr != nil {
		var resp blockblob.UploadResponse
		resp, err = client.Upload(ctx, streaming.NopCloser(bytes.NewReader(first[:n])), &blockblob.UploadOptions{
			HTTPHeaders: headers, Metadata: toAzureMetadata(opts.Metadata), AccessConditions: conditions,
			ImmutabilityPolicyMode: mode, ImmutabilityPolicyExpiryTime: until, LegalHold: hold,
		})
		etag, modified, version = resp.ETag, resp.LastModified, resp.VersionID
	} else {
		var ids []string
		if ids, size, err = stageBlocks(ctx, client, first, body); err == nil {
			var resp blockblob.CommitBlockListResponse
			resp, err = client.CommitBlockList(ctx, ids, &blockblob.CommitBlockListOptions{
				HTTPHeaders: headers, Metadata: toAzureMetadata(opts.Metadata), AccessConditions: conditions,
				ImmutabilityPolicyMode: mode, ImmutabilityPolicyExpiryTime: until, LegalHold: hold,
			})
			etag, modified, version = resp.ETag, resp.LastModified, resp.VersionID
		}
	}
	if err != nil {
		return storage.ObjectInfo{}, b.mapError(ctx, "put", key, err)
	}
	info := storage.ObjectInfo{
		Key: key, Size: size, ContentType: opts.ContentType, ETag: string(readValue(etag)), VersionID: readValue(version),
		ModifiedAt: readValue(modified), SHA256: opts.Metadata[storage.MetadataSHA256], Metadata: opts.Metadata, LegalHold: opts.LegalHold,
	}
	if until != nil {
		info.RetainUntil = *until
	}
	return info, nil
}

// stageBlocks uploads first and the rest of body as blocks of blockSize and answers their ids in order.
func stageBlocks(ctx context.Context, client *blockblob.Client, first []byte, body io.Reader) ([]string, int64, error) {
	var ids []string
	size := int64(0)
	buf, last := first, false
	for {
		id := buildBlockID(len(ids))
		if _, err := client.StageBlock(ctx, id, streaming.NopCloser(bytes.NewReader(buf)), nil); err != nil {
			return nil, 0, err
		}
		ids, size = append(ids, id), size+int64(len(buf))
		if last {
			return ids, size, nil
		}
		next := make([]byte, blockSize)
		n, err := io.ReadFull(body, next)
		switch {
		case errors.Is(err, io.EOF):
			return ids, size, nil
		case errors.Is(err, io.ErrUnexpectedEOF):
			last = true
		case err != nil:
			return nil, 0, err
		}
		buf = next[:n]
	}
}

func buildBlockID(index int) string {
	id := make([]byte, 4)
	binary.BigEndian.PutUint32(id, uint32(index)) //nolint:gosec // Azure takes at most 50,000 blocks
	return base64.StdEncoding.EncodeToString(id)
}

func (b *bucket) Open(ctx context.Context, key string, opts storage.OpenOptions) (io.ReadCloser, storage.ObjectInfo, error) {
	info, err := b.Stat(ctx, key)
	if err != nil {
		return nil, storage.ObjectInfo{}, err
	}
	if opts.Offset > 0 && opts.Offset >= info.Size {
		return nil, storage.ObjectInfo{}, storage.Rejectf("offset %d is past the end of %s", opts.Offset, key)
	}
	resp, err := b.container.NewBlobClient(key).DownloadStream(ctx, &blob.DownloadStreamOptions{
		Range:            blob.HTTPRange{Offset: opts.Offset, Count: opts.Length},
		AccessConditions: &blob.AccessConditions{ModifiedAccessConditions: &blob.ModifiedAccessConditions{IfMatch: to.Ptr(azcore.ETag(info.ETag))}},
	})
	if err != nil {
		return nil, storage.ObjectInfo{}, b.mapError(ctx, "open", key, err)
	}
	return resp.Body, info, nil
}

func (b *bucket) Stat(ctx context.Context, key string) (storage.ObjectInfo, error) {
	resp, err := b.container.NewBlobClient(key).GetProperties(ctx, nil)
	if err != nil {
		return storage.ObjectInfo{}, b.mapError(ctx, "stat", key, err)
	}
	metadata := fromAzureMetadata(resp.Metadata)
	return storage.ObjectInfo{
		Key: key, Size: readValue(resp.ContentLength), ContentType: readValue(resp.ContentType), ETag: string(readValue(resp.ETag)),
		VersionID: readValue(resp.VersionID), ModifiedAt: readValue(resp.LastModified), SHA256: metadata[storage.MetadataSHA256],
		Metadata: metadata, RetainUntil: readValue(resp.ImmutabilityPolicyExpiresOn), LegalHold: readValue(resp.LegalHold),
	}, nil
}

// Delete removes the base blob, which turns the current version into a previous one, then every version left. An
// account without versioning has none.
func (b *bucket) Delete(ctx context.Context, key string) error {
	client := b.container.NewBlobClient(key)
	_, err := client.Delete(ctx, &blob.DeleteOptions{DeleteSnapshots: to.Ptr(blob.DeleteSnapshotsOptionTypeInclude)})
	if err != nil && !bloberror.HasCode(err, bloberror.BlobNotFound) {
		return b.mapDeleteError(ctx, key, client, err)
	}
	versions, err := b.listVersions(ctx, key)
	if err != nil {
		return err
	}
	for _, versionID := range versions {
		versioned, err := client.WithVersionID(versionID)
		if err != nil {
			return storage.Rejectf("delete %s: %v", key, err)
		}
		if _, err = versioned.Delete(ctx, nil); err != nil && !bloberror.HasCode(err, bloberror.BlobNotFound) {
			return b.mapDeleteError(ctx, key, versioned, err)
		}
	}
	return nil
}

func (b *bucket) listVersions(ctx context.Context, key string) ([]string, error) {
	pager := b.container.NewListBlobsFlatPager(&container.ListBlobsFlatOptions{Prefix: to.Ptr(key), Include: container.ListBlobsInclude{Versions: true}})
	var versions []string
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, b.mapError(ctx, "delete", key, err)
		}
		for _, item := range page.Segment.BlobItems {
			if readValue(item.Name) == key && readValue(item.VersionID) != "" {
				versions = append(versions, *item.VersionID)
			}
		}
	}
	return versions, nil
}

func (b *bucket) mapDeleteError(ctx context.Context, key string, client *blob.Client, err error) error {
	if bloberror.HasCode(err, bloberror.BlobImmutableDueToPolicy) {
		return storage.Lockedf("delete %s: %v", key, err)
	}
	var resp *azcore.ResponseError
	if errors.As(err, &resp) && resp.StatusCode == http.StatusConflict {
		if props, propsErr := client.GetProperties(ctx, nil); propsErr == nil &&
			(readValue(props.LegalHold) || readValue(props.ImmutabilityPolicyExpiresOn).After(time.Now())) {
			return storage.Lockedf("delete %s: %v", key, err)
		}
	}
	return b.mapError(ctx, "delete", key, err)
}

func (b *bucket) List(ctx context.Context, prefix, cursor string, limit int) (storage.ListPage, error) {
	opts := &container.ListBlobsFlatOptions{MaxResults: to.Ptr(int32(limit))} //nolint:gosec // the port checked it: at most storage.MaxListLimit
	if prefix != "" {
		opts.Prefix = to.Ptr(prefix)
	}
	if cursor != "" {
		opts.Marker = to.Ptr(cursor)
	}
	resp, err := b.container.NewListBlobsFlatPager(opts).NextPage(ctx)
	if err != nil {
		return storage.ListPage{}, b.mapError(ctx, "list", prefix, err)
	}
	page := storage.ListPage{Cursor: readValue(resp.NextMarker)}
	for _, item := range resp.Segment.BlobItems {
		o := storage.ObjectInfo{Key: readValue(item.Name)}
		if p := item.Properties; p != nil {
			o.Size, o.ETag, o.ModifiedAt = readValue(p.ContentLength), string(readValue(p.ETag)), readValue(p.LastModified)
		}
		page.Objects = append(page.Objects, o)
	}
	return page, nil
}

func (b *bucket) SignGetURL(ctx context.Context, key string, ttl time.Duration, opts storage.SignOptions) (string, error) {
	return b.signURL(ctx, key, ttl, sas.BlobPermissions{Read: true}, opts.ContentType)
}

// SignPutURL answers a SAS that creates the blob; the PUT must also send x-ms-blob-type: BlockBlob.
func (b *bucket) SignPutURL(ctx context.Context, key string, ttl time.Duration, _ storage.SignOptions) (string, error) {
	return b.signURL(ctx, key, ttl, sas.BlobPermissions{Create: true, Write: true}, "")
}

// signURL signs with the account key when there is one (Azurite) and otherwise with a user delegation key, which
// the workload identity asks the service for.
func (b *bucket) signURL(ctx context.Context, key string, ttl time.Duration, perms sas.BlobPermissions, contentType string) (string, error) {
	now := time.Now().UTC()
	values := sas.BlobSignatureValues{
		StartTime: now.Add(-signSkew), ExpiryTime: now.Add(ttl), Permissions: perms.String(),
		ContainerName: b.name, BlobName: key, ContentType: contentType,
	}
	var params sas.QueryParameters
	var err error
	if b.backend.sharedKey != nil {
		params, err = values.SignWithSharedKey(b.backend.sharedKey)
	} else {
		var udc *service.UserDelegationCredential
		info := service.KeyInfo{Start: to.Ptr(values.StartTime.Format(sas.TimeFormat)), Expiry: to.Ptr(values.ExpiryTime.Format(sas.TimeFormat))}
		if udc, err = b.backend.client.GetUserDelegationCredential(ctx, info, nil); err != nil {
			return "", b.mapError(ctx, "sign", key, err)
		}
		params, err = values.SignWithUserDelegation(udc)
	}
	if err != nil {
		return "", storage.Rejectf("sign %s: %v", key, err)
	}
	return b.container.NewBlobClient(key).URL() + "?" + params.Encode(), nil
}

func (b *bucket) SetLegalHold(ctx context.Context, key string, on bool) error {
	if _, err := b.container.NewBlobClient(key).SetLegalHold(ctx, on, nil); err != nil {
		return b.mapError(ctx, "legal hold", key, err)
	}
	return nil
}

// CheckBucket reads the container's version-level immutability. Azure Storage always encrypts at rest, so
// Encryption always holds; a customer-managed key is the account's setting.
func (b *bucket) CheckBucket(ctx context.Context, req storage.BucketRequirements) error {
	props, err := b.container.GetProperties(ctx, nil)
	if err != nil {
		return b.mapError(ctx, "check bucket", b.name, err)
	}
	if req.Lock && !readValue(props.IsImmutableStorageWithVersioningEnabled) {
		return storage.Rejectf("container %s has no version-level immutability", b.name)
	}
	return nil
}

// toAzureMetadata swaps the port's hyphens for underscores: Azure metadata names are C# identifiers, and the port
// allows no underscore, so the swap is undone on read.
func toAzureMetadata(metadata map[string]string) map[string]*string {
	if len(metadata) == 0 {
		return nil
	}
	out := make(map[string]*string, len(metadata))
	for k, v := range metadata {
		out[strings.ReplaceAll(k, "-", "_")] = to.Ptr(v)
	}
	return out
}

func fromAzureMetadata(metadata map[string]*string) map[string]string {
	out := make(map[string]string, len(metadata))
	for k, v := range metadata {
		out[strings.ReplaceAll(strings.ToLower(k), "_", "-")] = readValue(v)
	}
	return out
}

// mapError turns network failures, throttling and 5xx into ErrUnavailable, a missing blob or container into
// ErrNotFound, a failed If-None-Match into ErrExists, an immutable blob into ErrLocked and the rest into ErrRejected.
func (b *bucket) mapError(ctx context.Context, op, key string, err error) error {
	return fmt.Errorf("storage: %s %s: %v: %w", op, key, err, classifyError(ctx, err))
}

func classifyError(ctx context.Context, err error) error {
	var resp *azcore.ResponseError
	if !errors.As(err, &resp) {
		if ctx.Err() != nil || !errors.Is(err, storage.ErrRejected) {
			return storage.ErrUnavailable
		}
		return storage.ErrRejected
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError:
		return storage.ErrUnavailable
	case bloberror.HasCode(err, bloberror.BlobNotFound, bloberror.ContainerNotFound) || resp.StatusCode == http.StatusNotFound:
		return storage.ErrNotFound
	case bloberror.HasCode(err, bloberror.BlobAlreadyExists, bloberror.ConditionNotMet) || resp.StatusCode == http.StatusPreconditionFailed:
		return storage.ErrExists
	case bloberror.HasCode(err, bloberror.BlobImmutableDueToPolicy):
		return storage.ErrLocked
	default:
		return storage.ErrRejected
	}
}

func readValue[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
