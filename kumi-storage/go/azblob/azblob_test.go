package azblob

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
)

func TestParseAccountName(t *testing.T) {
	for url, want := range map[string]string{
		"https://kumiprod.blob.core.windows.net/":    "kumiprod",
		"http://127.0.0.1:10000/devstoreaccount1/":   "devstoreaccount1",
		"http://azurite:10000/devstoreaccount1/x/y/": "devstoreaccount1",
	} {
		if got, err := parseAccountName(url); err != nil || got != want {
			t.Fatalf("%s: got %s %v", url, got, err)
		}
	}
	for _, url := range []string{"localhost", "http://localhost/"} {
		if _, err := parseAccountName(url); !errors.Is(err, storage.ErrRejected) {
			t.Fatalf("%s: got %v", url, err)
		}
	}
}

func TestNewRefusesAMissingOrBadAccount(t *testing.T) {
	if _, err := (Factory{}).Open(context.Background(), storage.Config{}); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("open without an account answered %v", err)
	}
	if _, err := New(storage.AzureConfig{AccountURL: "http://localhost/", AccountKey: "a2V5"}); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("new without an account name answered %v", err)
	}
	if _, err := New(storage.AzureConfig{AccountURL: "http://localhost/acct", AccountKey: "not base64!"}); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("new with a bad key answered %v", err)
	}
}

func TestMetadataNamesRoundTrip(t *testing.T) {
	in := map[string]string{"kumi-tenant": "t1", "origin": "x"}
	out := fromAzureMetadata(toAzureMetadata(in))
	if len(out) != 2 || out["kumi-tenant"] != "t1" || out["origin"] != "x" {
		t.Fatalf("got %v", out)
	}
	if toAzureMetadata(nil) != nil {
		t.Fatal("empty metadata is sent")
	}
	if got := fromAzureMetadata(map[string]*string{"Kumi_Class": nil}); got["kumi-class"] != "" {
		t.Fatalf("got %v", got)
	}
}

func TestClassifyError(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		err  error
		want error
	}{
		{&azcore.ResponseError{StatusCode: http.StatusNotFound, ErrorCode: "BlobNotFound"}, storage.ErrNotFound},
		{&azcore.ResponseError{StatusCode: http.StatusNotFound, ErrorCode: "ContainerNotFound"}, storage.ErrNotFound},
		{&azcore.ResponseError{StatusCode: http.StatusConflict, ErrorCode: "BlobAlreadyExists"}, storage.ErrExists},
		{&azcore.ResponseError{StatusCode: http.StatusPreconditionFailed, ErrorCode: "ConditionNotMet"}, storage.ErrExists},
		{&azcore.ResponseError{StatusCode: http.StatusConflict, ErrorCode: "BlobImmutableDueToPolicy"}, storage.ErrLocked},
		{&azcore.ResponseError{StatusCode: http.StatusServiceUnavailable, ErrorCode: "ServerBusy"}, storage.ErrUnavailable},
		{&azcore.ResponseError{StatusCode: http.StatusTooManyRequests}, storage.ErrUnavailable},
		{&azcore.ResponseError{StatusCode: http.StatusForbidden, ErrorCode: "AuthorizationFailure"}, storage.ErrRejected},
		{errors.New("dial tcp: connection refused"), storage.ErrUnavailable},
		{storage.Rejectf("body too short"), storage.ErrRejected},
	} {
		if got := classifyError(ctx, c.err); !errors.Is(got, c.want) {
			t.Fatalf("%v: got %v, want %v", c.err, got, c.want)
		}
	}
}
