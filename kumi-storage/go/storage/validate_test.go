package storage_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-storage/go/storage"
)

func TestValidateKey(t *testing.T) {
	for _, key := range []string{"a", "a/b.c", "tenant/change/2026-11.ndjson.gz", "ç/日本", "a b"} {
		if err := storage.ValidateKey(key); err != nil {
			t.Fatalf("%q: %v", key, err)
		}
	}
	for _, key := range []string{"", "/a", "a/", "a//b", "..", "a/..", "./a", "a\tb", "a\x7fb", "\xc3", strings.Repeat("a", 1025)} {
		if err := storage.ValidateKey(key); !errors.Is(err, storage.ErrRejected) {
			t.Fatalf("%q: got %v", key, err)
		}
	}
}

func TestValidatePrefix(t *testing.T) {
	for _, prefix := range []string{"", "a", "a/", "2026/0"} {
		if err := storage.ValidatePrefix(prefix); err != nil {
			t.Fatalf("%q: %v", prefix, err)
		}
	}
	for _, prefix := range []string{"/", "a//", "../"} {
		if err := storage.ValidatePrefix(prefix); !errors.Is(err, storage.ErrRejected) {
			t.Fatalf("%q: got %v", prefix, err)
		}
	}
}

func TestValidateBucketName(t *testing.T) {
	for _, name := range []string{"kiroku-archive", "abc", "a1-b2"} {
		if err := storage.ValidateBucketName(name); err != nil {
			t.Fatalf("%q: %v", name, err)
		}
	}
	for _, name := range []string{"", "ab", "Kiroku", "a--b", "-ab", "ab-", "a.b", strings.Repeat("a", 64)} {
		if err := storage.ValidateBucketName(name); !errors.Is(err, storage.ErrRejected) {
			t.Fatalf("%q: got %v", name, err)
		}
	}
}

func TestValidateSegment(t *testing.T) {
	for _, segment := range []string{"019b2f6e-6a43-7c3e-9a51-0d3f1c2b4a5e", "t_1", "kiroku-archive"} {
		if err := storage.ValidateSegment(segment); err != nil {
			t.Fatalf("%q: %v", segment, err)
		}
	}
	for _, segment := range []string{"", ".", "..", "a/b", "a..b", "-a", strings.Repeat("a", 129)} {
		if err := storage.ValidateSegment(segment); !errors.Is(err, storage.ErrRejected) {
			t.Fatalf("%q: got %v", segment, err)
		}
	}
}

func TestValidateMetadata(t *testing.T) {
	if err := storage.ValidateMetadata(map[string]string{"kumi-tenant": "t1", "origin": "a b"}); err != nil {
		t.Fatal(err)
	}
	for name, metadata := range map[string]map[string]string{
		"upper key":     {"Origin": "x"},
		"underscore":    {"a_b": "x"},
		"trailing dash": {"ab-": "x"},
		"non ascii":     {"note": "ç"},
		"too big":       {"note": strings.Repeat("x", 2048)},
	} {
		if err := storage.ValidateMetadata(metadata); !errors.Is(err, storage.ErrRejected) {
			t.Fatalf("%s: got %v", name, err)
		}
	}
}
