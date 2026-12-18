package s3

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/minio/minio-go/v7"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
)

func TestParseEndpoint(t *testing.T) {
	for _, c := range []struct {
		cfg      storage.S3Config
		endpoint string
		secure   bool
	}{
		{storage.S3Config{}, awsEndpoint, true},
		{storage.S3Config{Endpoint: "minio:9000", Secure: false}, "minio:9000", false},
		{storage.S3Config{Endpoint: "http://minio:9000", Secure: true}, "minio:9000", false},
		{storage.S3Config{Endpoint: "https://rgw.local/", Secure: false}, "rgw.local", true},
	} {
		endpoint, secure, err := parseEndpoint(c.cfg)
		if err != nil || endpoint != c.endpoint || secure != c.secure {
			t.Fatalf("%+v: got %s %v %v", c.cfg, endpoint, secure, err)
		}
	}
	for _, endpoint := range []string{"ftp://minio:21", "http://minio:9000/bucket", "http://"} {
		if _, _, err := parseEndpoint(storage.S3Config{Endpoint: endpoint}); !errors.Is(err, storage.ErrRejected) {
			t.Fatalf("%s: got %v", endpoint, err)
		}
	}
}

func TestNewPicksCredentialsAndEncryption(t *testing.T) {
	static := buildCredentials(storage.S3Config{AccessKey: "k", SecretKey: "s"})
	if v, err := static.GetWithContext(nil); err != nil || v.AccessKeyID != "k" {
		t.Fatalf("static credentials %+v, %v", v, err)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "from-env")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	if v, err := buildCredentials(storage.S3Config{}).GetWithContext(nil); err != nil || v.AccessKeyID != "from-env" {
		t.Fatalf("chain credentials %+v, %v", v, err)
	}
	b, err := New(storage.S3Config{Region: "sa-east-1", SSE: storage.SSEKMS, KMSKeyID: "alias/kumi"})
	if err != nil || b.sse == nil || b.Name() != ProviderName {
		t.Fatalf("new answered %+v, %v", b, err)
	}
	if b, err = New(storage.S3Config{SSE: storage.SSES3}); err != nil || b.sse == nil {
		t.Fatalf("new answered %+v, %v", b, err)
	}
	if _, err = (Factory{}).Open(context.Background(), storage.Config{S3: storage.S3Config{Endpoint: "ftp://x"}}); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("open with a bad endpoint answered %v", err)
	}
}

func TestMapError(t *testing.T) {
	b := &bucket{name: "b"}
	ctx := context.Background()
	for _, c := range []struct {
		err  error
		want error
	}{
		{minio.ErrorResponse{Code: "NoSuchKey", StatusCode: http.StatusNotFound}, storage.ErrNotFound},
		{minio.ErrorResponse{Code: "NoSuchBucket", StatusCode: http.StatusNotFound}, storage.ErrNotFound},
		{minio.ErrorResponse{Code: "PreconditionFailed", StatusCode: http.StatusPreconditionFailed}, storage.ErrExists},
		{minio.ErrorResponse{Code: "SlowDown", StatusCode: http.StatusServiceUnavailable}, storage.ErrUnavailable},
		{minio.ErrorResponse{Code: "InternalError", StatusCode: http.StatusInternalServerError}, storage.ErrUnavailable},
		{minio.ErrorResponse{StatusCode: http.StatusTooManyRequests}, storage.ErrUnavailable},
		{minio.ErrorResponse{Code: "AccessDenied", Message: "Object is WORM protected and cannot be overwritten", StatusCode: http.StatusForbidden}, storage.ErrLocked},
		{minio.ErrorResponse{Code: "AccessDenied", Message: "Access Denied.", StatusCode: http.StatusForbidden}, storage.ErrRejected},
		{minio.ErrorResponse{Code: "InvalidRequest", StatusCode: http.StatusBadRequest}, storage.ErrRejected},
		{context.DeadlineExceeded, storage.ErrUnavailable},
	} {
		if got := b.mapError(ctx, "op", "k", c.err); !errors.Is(got, c.want) {
			t.Fatalf("%v: got %v, want %v", c.err, got, c.want)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if got := b.mapError(cancelled, "op", "k", errors.New("context canceled")); !errors.Is(got, storage.ErrUnavailable) {
		t.Fatalf("a cancelled call answered %v", got)
	}
}
