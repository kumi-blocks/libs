package storagetest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
)

// Capability is what an environment may lack; a case that needs a missing one skips with the reason the backend gave.
type Capability string

const (
	CapLock       Capability = "lock"
	CapLegalHold  Capability = "legal-hold"
	CapSignedURL  Capability = "signed-url"
	CapRange      Capability = "range"
	CapEncryption Capability = "encryption"
	// CapWORM is a bucket CheckBucket accepts with Lock: the provider itself enforces the retention.
	CapWORM Capability = "worm"
	// CapOutage is an environment that can answer as a provider that is down.
	CapOutage Capability = "outage"
)

type BucketKind int

const (
	// Plain is a bucket without object lock.
	Plain BucketKind = iota
	// Locked is a bucket with object lock (S3), version-level immutability (Azure), object retention (GCS) or the
	// simulated lock of localfs.
	Locked
	// Missing is a bucket that does not exist.
	Missing
	// Unreachable is a bucket on a provider that does not answer.
	Unreachable
)

const (
	retentionHold  = 4 * time.Second
	clockTolerance = 2 * time.Second
	partedSize     = 11 << 20
	signTTL        = 5 * time.Minute
)

type Suite struct {
	// OpenBucket answers a guarded bucket, from storage.Client.OpenBucket, of the asked kind.
	OpenBucket func(t *testing.T, kind BucketKind) storage.Bucket
	// Missing names each capability the environment lacks, with the reason the cases that need it skip.
	Missing map[Capability]string
	// SignedPutHeaders are the provider headers a signed PUT must also send (x-ms-blob-type on Azure).
	SignedPutHeaders http.Header
	HTTPClient       *http.Client
}

// Run runs every case; each one writes under a tenant scope of its own, so cases never see each other's objects.
func (s Suite) Run(t *testing.T) {
	cases := []struct {
		name  string
		needs []Capability
		run   func(t *testing.T)
	}{
		{"put and open", nil, s.checkPutAndOpen},
		{"unknown size in parts", nil, s.checkUnknownSize},
		{"sha256 checked on upload", nil, s.checkSHA256},
		{"if absent", nil, s.checkIfAbsent},
		{"overwrite", nil, s.checkOverwrite},
		{"range", []Capability{CapRange}, s.checkRange},
		{"stat and not found", nil, s.checkNotFound},
		{"delete", nil, s.checkDelete},
		{"list", nil, s.checkList},
		{"tenant isolation", nil, s.checkTenantIsolation},
		{"invalid input", nil, s.checkInvalidInput},
		{"signed get url", []Capability{CapSignedURL}, s.checkSignedGet},
		{"signed put url", []Capability{CapSignedURL}, s.checkSignedPut},
		{"check bucket", nil, s.checkBucketRequirements},
		{"check bucket lock", []Capability{CapWORM}, s.checkBucketLock},
		{"check bucket encryption", []Capability{CapEncryption}, s.checkBucketEncryption},
		{"retention", []Capability{CapLock}, s.checkRetention},
		{"legal hold", []Capability{CapLegalHold}, s.checkLegalHold},
		{"lock refused on a plain bucket", []Capability{CapLock}, s.checkLockOnPlainBucket},
		{"unavailable", []Capability{CapOutage}, s.checkUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, capability := range c.needs {
				if reason, missing := s.Missing[capability]; missing {
					t.Skipf("no %s: %s", capability, reason)
				}
			}
			c.run(t)
		})
	}
}

func (s Suite) openScoped(t *testing.T, kind BucketKind) storage.Bucket {
	t.Helper()
	scoped, err := storage.ScopeToTenant(s.OpenBucket(t, kind), BuildRandomID())
	if err != nil {
		t.Fatal(err)
	}
	return scoped
}

func (s Suite) checkPutAndOpen(t *testing.T) {
	b := s.openScoped(t, Plain)
	body := []byte("kumi storage conformance")
	sum := sha256.Sum256(body)
	info, err := b.Put(t.Context(), "dir/object.txt", bytes.NewReader(body), storage.PutOptions{
		ContentType: "text/plain", Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:]),
		Metadata: map[string]string{"origin": "conformance"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if info.Key != "dir/object.txt" || info.Size != int64(len(body)) || info.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("put answered %+v", info)
	}
	got, opened := readAll(t, b, "dir/object.txt", storage.OpenOptions{})
	if !bytes.Equal(got, body) {
		t.Fatalf("read %q, want %q", got, body)
	}
	stat, err := b.Stat(t.Context(), "dir/object.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range []storage.ObjectInfo{opened, stat} {
		if info.Key != "dir/object.txt" || info.Size != int64(len(body)) || info.ContentType != "text/plain" ||
			info.SHA256 != hex.EncodeToString(sum[:]) || info.Metadata["origin"] != "conformance" ||
			info.Metadata[storage.MetadataTenant] == "" || info.ModifiedAt.IsZero() {
			t.Fatalf("object info %+v", info)
		}
	}
}

func (s Suite) checkUnknownSize(t *testing.T) {
	b := s.openScoped(t, Plain)
	body := BuildRandomBytes(t, partedSize)
	sum := sha256.Sum256(body)
	info, err := b.Put(t.Context(), "big.bin", onlyReader{bytes.NewReader(body)}, storage.PutOptions{
		ContentType: "application/octet-stream", Size: storage.UnknownSize, SHA256: hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	if info.Size != int64(len(body)) {
		t.Fatalf("put answered size %d, want %d", info.Size, len(body))
	}
	if got, _ := readAll(t, b, "big.bin", storage.OpenOptions{}); !bytes.Equal(got, body) {
		t.Fatalf("read %d bytes that differ from the %d written", len(got), len(body))
	}
	unsigned, err := b.Put(t.Context(), "unsigned.bin", onlyReader{bytes.NewReader(body[:1000])}, storage.PutOptions{Size: storage.UnknownSize})
	if err != nil {
		t.Fatal(err)
	}
	if want := sha256.Sum256(body[:1000]); unsigned.SHA256 != hex.EncodeToString(want[:]) || unsigned.Size != 1000 {
		t.Fatalf("put without a digest answered %+v", unsigned)
	}
}

func (s Suite) checkSHA256(t *testing.T) {
	b := s.openScoped(t, Plain)
	body := []byte("the body the digest is not of")
	wrong := sha256.Sum256([]byte("another body"))
	for _, size := range []int64{int64(len(body)), storage.UnknownSize} {
		_, err := b.Put(t.Context(), "wrong.txt", bytes.NewReader(body), storage.PutOptions{Size: size, SHA256: hex.EncodeToString(wrong[:])})
		if !errors.Is(err, storage.ErrRejected) {
			t.Fatalf("size %d: put with a wrong digest answered %v, want ErrRejected", size, err)
		}
		if _, err = b.Stat(t.Context(), "wrong.txt"); !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("size %d: an upload with a wrong digest left an object: %v", size, err)
		}
	}
	_, err := b.Put(t.Context(), "short.txt", bytes.NewReader(body), storage.PutOptions{Size: int64(len(body)) + 5})
	if !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("put of a body shorter than its size answered %v, want ErrRejected", err)
	}
}

func (s Suite) checkIfAbsent(t *testing.T) {
	b := s.openScoped(t, Plain)
	putText(t, b, "once.txt", "first", storage.PutOptions{IfAbsent: true})
	_, err := b.Put(t.Context(), "once.txt", strings.NewReader("second"), storage.PutOptions{Size: 6, IfAbsent: true})
	if !errors.Is(err, storage.ErrExists) {
		t.Fatalf("second put if absent answered %v, want ErrExists", err)
	}
	_, err = b.Put(t.Context(), "once.txt", strings.NewReader("parted"), storage.PutOptions{Size: storage.UnknownSize, IfAbsent: true})
	if !errors.Is(err, storage.ErrExists) {
		t.Fatalf("second put if absent of unknown size answered %v, want ErrExists", err)
	}
	if got, _ := readAll(t, b, "once.txt", storage.OpenOptions{}); string(got) != "first" {
		t.Fatalf("read %q after a refused put, want first", got)
	}
}

func (s Suite) checkOverwrite(t *testing.T) {
	b := s.openScoped(t, Plain)
	putText(t, b, "doc.txt", "one", storage.PutOptions{})
	putText(t, b, "doc.txt", "two", storage.PutOptions{})
	if got, _ := readAll(t, b, "doc.txt", storage.OpenOptions{}); string(got) != "two" {
		t.Fatalf("read %q, want two", got)
	}
}

func (s Suite) checkRange(t *testing.T) {
	b := s.openScoped(t, Plain)
	putText(t, b, "range.txt", "0123456789", storage.PutOptions{SHA256: buildDigest("0123456789")})
	middle, info := readAll(t, b, "range.txt", storage.OpenOptions{Offset: 2, Length: 3})
	if string(middle) != "234" || info.Size != 10 {
		t.Fatalf("range 2+3 read %q, size %d", middle, info.Size)
	}
	if tail, _ := readAll(t, b, "range.txt", storage.OpenOptions{Offset: 7}); string(tail) != "789" {
		t.Fatalf("range 7- read %q", tail)
	}
	if past, _ := readAll(t, b, "range.txt", storage.OpenOptions{Offset: 8, Length: 10}); string(past) != "89" {
		t.Fatalf("range 8+10 read %q", past)
	}
}

func (s Suite) checkNotFound(t *testing.T) {
	b := s.openScoped(t, Plain)
	if _, err := b.Stat(t.Context(), "absent.txt"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("stat of a missing key answered %v", err)
	}
	if _, _, err := b.Open(t.Context(), "absent.txt", storage.OpenOptions{}); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("open of a missing key answered %v", err)
	}
	missing := s.OpenBucket(t, Missing)
	if _, err := missing.Stat(t.Context(), "any.txt"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("stat in a missing bucket answered %v", err)
	}
	if err := missing.CheckBucket(t.Context(), storage.BucketRequirements{}); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("check of a missing bucket answered %v", err)
	}
}

func (s Suite) checkDelete(t *testing.T) {
	b := s.openScoped(t, Plain)
	putText(t, b, "gone.txt", "bye", storage.PutOptions{})
	putText(t, b, "gone.txt", "bye again", storage.PutOptions{})
	if err := b.Delete(t.Context(), "gone.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Stat(t.Context(), "gone.txt"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("stat after delete answered %v", err)
	}
	if err := b.Delete(t.Context(), "gone.txt"); err != nil {
		t.Fatalf("delete of a missing key answered %v", err)
	}
}

func (s Suite) checkList(t *testing.T) {
	b := s.openScoped(t, Plain)
	want := []string{"2026/01/a.json", "2026/01/b.json", "2026/02/a.json", "2026/02/b.json", "2026/02/c.json"}
	for _, k := range slices.Backward(want) {
		putText(t, b, k, k, storage.PutOptions{})
	}
	putText(t, b, "other/x.json", "x", storage.PutOptions{})
	var got []string
	cursor, pages := "", 0
	for {
		page, err := b.List(t.Context(), "2026/", cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		if len(page.Objects) > 2 {
			t.Fatalf("page of %d objects, limit 2", len(page.Objects))
		}
		for _, o := range page.Objects {
			if o.Size != int64(len(o.Key)) {
				t.Fatalf("listed %+v", o)
			}
			got = append(got, o.Key)
		}
		if page.Cursor == "" {
			break
		}
		cursor = page.Cursor
	}
	if !slices.Equal(got, want) || pages < 3 {
		t.Fatalf("listed %v in %d pages, want %v in at least 3", got, pages, want)
	}
	page, err := b.List(t.Context(), "2026/02/", "", 0)
	if err != nil || len(page.Objects) != 3 || page.Cursor != "" {
		t.Fatalf("list of 2026/02/ answered %+v, %v", page, err)
	}
}

func (s Suite) checkTenantIsolation(t *testing.T) {
	raw := s.OpenBucket(t, Plain)
	tenantA, tenantB := BuildRandomID(), BuildRandomID()
	a, _ := storage.ScopeToTenant(raw, tenantA)
	b, _ := storage.ScopeToTenant(raw, tenantB)
	putText(t, a, "secret.txt", "of a", storage.PutOptions{})
	if _, err := b.Stat(t.Context(), "secret.txt"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("tenant b stat of a's key answered %v", err)
	}
	if _, _, err := b.Open(t.Context(), "secret.txt", storage.OpenOptions{}); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("tenant b open of a's key answered %v", err)
	}
	if page, err := b.List(t.Context(), "", "", 0); err != nil || len(page.Objects) != 0 {
		t.Fatalf("tenant b listed %+v, %v", page, err)
	}
	if err := b.Delete(t.Context(), "secret.txt"); err != nil {
		t.Fatal(err)
	}
	for _, escape := range []string{"../" + tenantA + "/secret.txt", "/" + tenantA + "/secret.txt", "x/../../" + tenantA + "/secret.txt"} {
		if _, err := b.Stat(t.Context(), escape); !errors.Is(err, storage.ErrRejected) {
			t.Fatalf("tenant b stat of %q answered %v, want ErrRejected", escape, err)
		}
	}
	if got, _ := readAll(t, a, "secret.txt", storage.OpenOptions{}); string(got) != "of a" {
		t.Fatalf("tenant a read %q after b's delete", got)
	}
	stat, err := raw.Stat(t.Context(), tenantA+"/secret.txt")
	if err != nil || stat.Metadata[storage.MetadataTenant] != tenantA {
		t.Fatalf("raw stat answered %+v, %v", stat, err)
	}
	page, err := a.List(t.Context(), "", "", 0)
	if err != nil || len(page.Objects) != 1 || page.Objects[0].Key != "secret.txt" {
		t.Fatalf("tenant a listed %+v, %v", page, err)
	}
}

func (s Suite) checkInvalidInput(t *testing.T) {
	b := s.openScoped(t, Plain)
	ctx := t.Context()
	for _, key := range []string{"", "/abs", "a//b", "a/../b", "./a", "a\x00b", "a\nb", string([]byte{0xff}), strings.Repeat("k", storage.MaxKeyLength+1)} {
		if _, err := b.Put(ctx, key, strings.NewReader("x"), storage.PutOptions{Size: 1}); !errors.Is(err, storage.ErrRejected) {
			t.Fatalf("put of key %q answered %v", key, err)
		}
	}
	for name, opts := range map[string]storage.PutOptions{
		"metadata key":   {Size: 1, Metadata: map[string]string{"Bad_Key": "x"}},
		"metadata value": {Size: 1, Metadata: map[string]string{"note": "line\nbreak"}},
		"digest":         {Size: 1, SHA256: "nothex"},
		"size":           {Size: -2},
		"past retention": {Size: 1, Retention: &storage.Retention{Until: time.Now().Add(-time.Hour)}},
	} {
		if _, err := b.Put(ctx, "ok.txt", strings.NewReader("x"), opts); !errors.Is(err, storage.ErrRejected) {
			t.Fatalf("put with a bad %s answered %v", name, err)
		}
	}
	if _, _, err := b.Open(ctx, "ok.txt", storage.OpenOptions{Offset: -1}); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("open with a negative offset answered %v", err)
	}
	if _, err := b.List(ctx, "", "", storage.MaxListLimit+1); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("list over the limit answered %v", err)
	}
	if _, err := b.SignGetURL(ctx, "ok.txt", storage.MaxSignTTL+time.Second, storage.SignOptions{}); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("sign over the longest ttl answered %v", err)
	}
	if _, err := storage.ScopeToTenant(b, "../other"); !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("scope to ../other answered %v", err)
	}
}

func (s Suite) checkSignedGet(t *testing.T) {
	b := s.openScoped(t, Plain)
	putText(t, b, "signed.txt", "fetched without credentials", storage.PutOptions{ContentType: "text/plain"})
	url, err := b.SignGetURL(t.Context(), "signed.txt", signTTL, storage.SignOptions{})
	if err != nil {
		t.Fatal(err)
	}
	status, body := s.callURL(t, http.MethodGet, url, nil, nil)
	if status != http.StatusOK || string(body) != "fetched without credentials" {
		t.Fatalf("signed GET answered %d %q", status, body)
	}
}

func (s Suite) checkSignedPut(t *testing.T) {
	b := s.openScoped(t, Plain)
	url, err := b.SignPutURL(t.Context(), "uploaded.txt", signTTL, storage.SignOptions{ContentType: "text/plain"})
	if err != nil {
		t.Fatal(err)
	}
	header := s.SignedPutHeaders.Clone()
	if header == nil {
		header = http.Header{}
	}
	header.Set("Content-Type", "text/plain")
	if status, body := s.callURL(t, http.MethodPut, url, header, []byte("sent by a browser")); status/100 != 2 {
		t.Fatalf("signed PUT answered %d %q", status, body)
	}
	if got, _ := readAll(t, b, "uploaded.txt", storage.OpenOptions{}); string(got) != "sent by a browser" {
		t.Fatalf("read %q after the signed PUT", got)
	}
}

func (s Suite) checkBucketRequirements(t *testing.T) {
	if err := s.OpenBucket(t, Plain).CheckBucket(t.Context(), storage.BucketRequirements{}); err != nil {
		t.Fatalf("check of a plain bucket answered %v", err)
	}
	err := s.OpenBucket(t, Plain).CheckBucket(t.Context(), storage.BucketRequirements{Lock: true})
	if !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("lock check of a plain bucket answered %v, want ErrRejected", err)
	}
}

func (s Suite) checkBucketLock(t *testing.T) {
	if err := s.OpenBucket(t, Locked).CheckBucket(t.Context(), storage.BucketRequirements{Lock: true}); err != nil {
		t.Fatalf("lock check of a locked bucket answered %v", err)
	}
}

func (s Suite) checkBucketEncryption(t *testing.T) {
	if err := s.OpenBucket(t, Plain).CheckBucket(t.Context(), storage.BucketRequirements{Encryption: true}); err != nil {
		t.Fatalf("encryption check answered %v", err)
	}
}

func (s Suite) checkRetention(t *testing.T) {
	b := s.openScoped(t, Locked)
	until := time.Now().Add(retentionHold).Truncate(time.Second).Add(time.Second)
	putText(t, b, "locked.txt", "kept", storage.PutOptions{IfAbsent: true, Retention: &storage.Retention{Until: until}})
	info, err := b.Stat(t.Context(), "locked.txt")
	if err != nil {
		t.Fatal(err)
	}
	if info.RetainUntil.Sub(until).Abs() > clockTolerance {
		t.Fatalf("retained until %s, want %s", info.RetainUntil, until)
	}
	if err = b.Delete(t.Context(), "locked.txt"); !errors.Is(err, storage.ErrLocked) {
		t.Fatalf("delete under retention answered %v, want ErrLocked", err)
	}
	_, err = b.Put(t.Context(), "locked.txt", strings.NewReader("replaced"), storage.PutOptions{Size: 8, IfAbsent: true})
	if !errors.Is(err, storage.ErrExists) {
		t.Fatalf("put if absent over a retained object answered %v, want ErrExists", err)
	}
	if got, _ := readAll(t, b, "locked.txt", storage.OpenOptions{}); string(got) != "kept" {
		t.Fatalf("read %q under retention", got)
	}
	time.Sleep(time.Until(until) + clockTolerance)
	if err = b.Delete(t.Context(), "locked.txt"); err != nil {
		t.Fatalf("delete after the retention answered %v", err)
	}
	if _, err = b.Stat(t.Context(), "locked.txt"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("stat after the delete answered %v", err)
	}
}

func (s Suite) checkLegalHold(t *testing.T) {
	b := s.openScoped(t, Locked)
	putText(t, b, "held.txt", "evidence", storage.PutOptions{LegalHold: true})
	if info, err := b.Stat(t.Context(), "held.txt"); err != nil || !info.LegalHold {
		t.Fatalf("stat of a held object answered %+v, %v", info, err)
	}
	if err := b.Delete(t.Context(), "held.txt"); !errors.Is(err, storage.ErrLocked) {
		t.Fatalf("delete under legal hold answered %v, want ErrLocked", err)
	}
	if err := b.SetLegalHold(t.Context(), "held.txt", false); err != nil {
		t.Fatal(err)
	}
	if err := b.Delete(t.Context(), "held.txt"); err != nil {
		t.Fatalf("delete after the hold was lifted answered %v", err)
	}
	putText(t, b, "later.txt", "held afterwards", storage.PutOptions{})
	if err := b.SetLegalHold(t.Context(), "later.txt", true); err != nil {
		t.Fatal(err)
	}
	if err := b.Delete(t.Context(), "later.txt"); !errors.Is(err, storage.ErrLocked) {
		t.Fatalf("delete after a hold was set answered %v, want ErrLocked", err)
	}
	if err := b.SetLegalHold(t.Context(), "later.txt", false); err != nil {
		t.Fatal(err)
	}
	if err := b.Delete(t.Context(), "later.txt"); err != nil {
		t.Fatal(err)
	}
}

func (s Suite) checkLockOnPlainBucket(t *testing.T) {
	b := s.openScoped(t, Plain)
	_, err := b.Put(t.Context(), "nolock.txt", strings.NewReader("x"), storage.PutOptions{
		Size: 1, Retention: &storage.Retention{Until: time.Now().Add(time.Hour)},
	})
	if !errors.Is(err, storage.ErrRejected) {
		t.Fatalf("retention on a plain bucket answered %v, want ErrRejected", err)
	}
	if _, err = b.Stat(t.Context(), "nolock.txt"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("a refused retention left an object: %v", err)
	}
}

func (s Suite) checkUnavailable(t *testing.T) {
	b := s.OpenBucket(t, Unreachable)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := b.Stat(ctx, "any.txt"); !errors.Is(err, storage.ErrUnavailable) {
		t.Fatalf("stat on an unreachable provider answered %v, want ErrUnavailable", err)
	}
	if _, err := b.Put(ctx, "any.txt", strings.NewReader("x"), storage.PutOptions{Size: 1}); !errors.Is(err, storage.ErrUnavailable) {
		t.Fatalf("put on an unreachable provider answered %v, want ErrUnavailable", err)
	}
}

func (s Suite) callURL(t *testing.T, method, url string, header http.Header, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if header != nil {
		req.Header = header
	}
	client := s.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, got
}

func putText(t *testing.T, b storage.Bucket, key, text string, opts storage.PutOptions) storage.ObjectInfo {
	t.Helper()
	opts.Size = int64(len(text))
	info, err := b.Put(t.Context(), key, strings.NewReader(text), opts)
	if err != nil {
		t.Fatalf("put %s: %v", key, err)
	}
	return info
}

func readAll(t *testing.T, b storage.Bucket, key string, opts storage.OpenOptions) ([]byte, storage.ObjectInfo) {
	t.Helper()
	body, info, err := b.Open(t.Context(), key, opts)
	if err != nil {
		t.Fatalf("open %s: %v", key, err)
	}
	defer func() { _ = body.Close() }()
	got, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read %s: %v", key, err)
	}
	return got, info
}

func buildDigest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// BuildRandomID is a fresh key segment, for a tenant or a test's own prefix.
func BuildRandomID() string {
	return fmt.Sprintf("t-%x", BuildRandomBytes(nil, 8))
}

func BuildRandomBytes(t testing.TB, n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil && t != nil {
		t.Fatal(err)
	}
	return b
}

// onlyReader hides Seek and ReadAt, so a backend cannot learn the size from the body.
type onlyReader struct {
	r io.Reader
}

func (o onlyReader) Read(p []byte) (int, error) { return o.r.Read(p) }
