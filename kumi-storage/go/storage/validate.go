package storage

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxKeyLength     = 1024
	maxMetadataBytes = 2048
	maxSegmentLength = 128
)

var (
	// bucketPattern is what S3, Azure containers and GCS all accept.
	bucketPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
	segmentPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	metadataPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}[a-z0-9]$`)
	sha256Pattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func ValidateBucketName(name string) error {
	if !bucketPattern.MatchString(name) || strings.Contains(name, "--") {
		return Rejectf("bucket name %q is not 3 to 63 lowercase letters, digits and single hyphens", name)
	}
	return nil
}

// ValidateKey refuses an empty key, a leading slash, an empty, "." or ".." segment, a control character and
// anything that is not UTF-8.
func ValidateKey(key string) error {
	if key == "" {
		return Rejectf("empty key")
	}
	if len(key) > MaxKeyLength {
		return Rejectf("key longer than %d bytes", MaxKeyLength)
	}
	if !utf8.ValidString(key) {
		return Rejectf("key %q is not UTF-8", key)
	}
	if strings.HasPrefix(key, "/") {
		return Rejectf("key %q starts with a slash", key)
	}
	if strings.ContainsFunc(key, unicode.IsControl) {
		return Rejectf("key %q has a control character", key)
	}
	for segment := range strings.SplitSeq(key, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return Rejectf("key %q has an empty, . or .. segment", key)
		}
	}
	return nil
}

// ValidatePrefix accepts the empty prefix and any prefix of a valid key.
func ValidatePrefix(prefix string) error {
	if prefix == "" {
		return nil
	}
	return ValidateKey(strings.TrimSuffix(prefix, "/") + "/x")
}

// ValidateSegment is a tenant id or another single path segment.
func ValidateSegment(segment string) error {
	if !segmentPattern.MatchString(segment) || segment == "." || segment == ".." || strings.Contains(segment, "..") {
		return Rejectf("%q is not a key segment of up to %d letters, digits, '_', '-' and '.'", segment, maxSegmentLength)
	}
	return nil
}

func ValidateMetadata(metadata map[string]string) error {
	total := 0
	for k, v := range metadata {
		if !metadataPattern.MatchString(k) {
			return Rejectf("metadata key %q is not lowercase letters, digits and hyphens", k)
		}
		for _, r := range v {
			if r < 0x20 || r > 0x7e {
				return Rejectf("metadata %q is not printable ASCII", k)
			}
		}
		total += len(k) + len(v)
	}
	if total > maxMetadataBytes {
		return Rejectf("metadata takes %d bytes, more than %d", total, maxMetadataBytes)
	}
	return nil
}

func validatePutOptions(opts PutOptions, now time.Time) error {
	if opts.Size < UnknownSize {
		return Rejectf("size %d is neither a length nor UnknownSize", opts.Size)
	}
	if opts.SHA256 != "" && !sha256Pattern.MatchString(opts.SHA256) {
		return Rejectf("sha256 %q is not 64 lowercase hex digits", opts.SHA256)
	}
	if opts.Retention != nil && !opts.Retention.Until.After(now) {
		return Rejectf("retention until %s is not in the future", opts.Retention.Until.Format(time.RFC3339))
	}
	return ValidateMetadata(opts.Metadata)
}

func validateOpenOptions(opts OpenOptions) error {
	if opts.Offset < 0 || opts.Length < 0 {
		return Rejectf("range offset %d length %d is negative", opts.Offset, opts.Length)
	}
	return nil
}

func validateTTL(ttl time.Duration) error {
	if ttl <= 0 || ttl > MaxSignTTL {
		return Rejectf("signed URL ttl %s is not between 0 and %s", ttl, MaxSignTTL)
	}
	return nil
}

func validateLimit(limit int) (int, error) {
	switch {
	case limit == 0:
		return MaxListLimit, nil
	case limit < 0 || limit > MaxListLimit:
		return 0, Rejectf("list limit %d is not between 1 and %d", limit, MaxListLimit)
	default:
		return limit, nil
	}
}
