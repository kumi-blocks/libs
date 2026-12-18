package gcs

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	gstorage "cloud.google.com/go/storage"
	"google.golang.org/api/googleapi"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
)

func TestClassifyError(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		err  error
		want error
	}{
		{gstorage.ErrObjectNotExist, storage.ErrNotFound},
		{gstorage.ErrBucketNotExist, storage.ErrNotFound},
		{&googleapi.Error{Code: http.StatusNotFound}, storage.ErrNotFound},
		{&googleapi.Error{Code: http.StatusPreconditionFailed}, storage.ErrExists},
		{&googleapi.Error{Code: http.StatusTooManyRequests}, storage.ErrUnavailable},
		{&googleapi.Error{Code: http.StatusBadGateway}, storage.ErrUnavailable},
		{&googleapi.Error{Code: http.StatusForbidden}, storage.ErrRejected},
		{errors.New("dial tcp: connection refused"), storage.ErrUnavailable},
		{storage.Rejectf("short body"), storage.ErrRejected},
	} {
		if got := classifyError(ctx, c.err); !errors.Is(got, c.want) {
			t.Fatalf("%v: got %v, want %v", c.err, got, c.want)
		}
	}
}

func TestToObjectInfo(t *testing.T) {
	until := time.Now().Add(time.Hour).UTC()
	info := toObjectInfo(&gstorage.ObjectAttrs{
		Name: "a", Size: 3, Generation: 7, TemporaryHold: true, Metadata: map[string]string{storage.MetadataSHA256: "abc"},
		Retention: &gstorage.ObjectRetention{Mode: retentionMode, RetainUntil: until},
	})
	if info.Key != "a" || info.Size != 3 || info.VersionID != "7" || !info.LegalHold || info.SHA256 != "abc" || !info.RetainUntil.Equal(until) {
		t.Fatalf("got %+v", info)
	}
	if empty := toObjectInfo(nil); empty.Key != "" {
		t.Fatalf("got %+v", empty)
	}
	if info = toObjectInfo(&gstorage.ObjectAttrs{Name: "b"}); info.Metadata == nil {
		t.Fatal("metadata is nil")
	}
}

func TestNewWithAnEmulatorNeedsNoCredentials(t *testing.T) {
	b, err := (Factory{}).Open(context.Background(), storage.Config{GCS: storage.GCSConfig{Endpoint: "http://127.0.0.1:1/storage/v1/"}})
	if err != nil || b.Name() != ProviderName {
		t.Fatalf("open answered %v, %v", b, err)
	}
}
