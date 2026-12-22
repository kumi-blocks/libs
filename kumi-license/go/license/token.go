package license

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

const (
	algorithm  = "ES256"
	headerType = "kumi-license+jwt"
	sigSize    = 64
)

var (
	ErrInvalid = errors.New("license: invalid")
	// ErrRegistryMode is a license of one kind of installation in the other: the hash of a tenants file with no file,
	// or a tenants file with no hash.
	ErrRegistryMode = errors.New("license: does not fit the tenant registry of this installation")
	// ErrRegistryMismatch is a tenants file that is not the one the license was issued with.
	ErrRegistryMismatch = errors.New("license: the tenants file is not the one of the license")
	b64                 = base64.RawURLEncoding
	errNoSigner         = errors.New("license: signer is required")
)

type Signer interface {
	KeyID() string
	Sign(ctx context.Context, signingInput []byte) ([]byte, error)
}

type header struct {
	Algorithm string `json:"alg"`
	KeyID     string `json:"kid"`
	Type      string `json:"typ"`
}

func Issue(ctx context.Context, signer Signer, l License) ([]byte, error) {
	if signer == nil {
		return nil, errNoSigner
	}
	if err := l.Validate(); err != nil {
		return nil, fmt.Errorf("license: %w", err)
	}
	head, err := json.Marshal(header{Algorithm: algorithm, KeyID: signer.KeyID(), Type: headerType})
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(l)
	if err != nil {
		return nil, err
	}
	input := b64.EncodeToString(head) + "." + b64.EncodeToString(payload)
	sig, err := signer.Sign(ctx, []byte(input))
	if err != nil {
		return nil, fmt.Errorf("license: sign: %w", err)
	}
	if len(sig) != sigSize {
		return nil, fmt.Errorf("license: signer returned %d bytes, want a raw ES256 signature", len(sig))
	}
	return []byte(input + "." + b64.EncodeToString(sig) + "\n"), nil
}

type Verifier struct {
	keys TrustedKeys
}

func NewVerifier(keys TrustedKeys) (*Verifier, error) {
	if len(keys) == 0 {
		return nil, errors.New("license: no trusted license keys")
	}
	return &Verifier{keys: keys}, nil
}

func (v *Verifier) Verify(raw []byte) (License, error) {
	parts := strings.Split(string(bytes.TrimSpace(raw)), ".")
	if len(parts) != 3 {
		return License{}, invalidf("not a compact JWS")
	}
	var head header
	if err := decodeSegment(parts[0], &head); err != nil {
		return License{}, err
	}
	if head.Algorithm != algorithm || head.Type != headerType {
		return License{}, invalidf("header alg %q typ %q, want %s %s", head.Algorithm, head.Type, algorithm, headerType)
	}
	key, ok := v.keys[head.KeyID]
	if !ok {
		return License{}, invalidf("unknown key %q", head.KeyID)
	}
	if err := verifySignature(key, parts[0]+"."+parts[1], parts[2]); err != nil {
		return License{}, err
	}
	var l License
	if err := decodeSegment(parts[1], &l); err != nil {
		return License{}, err
	}
	if err := l.Validate(); err != nil {
		return License{}, invalidf("%v", err)
	}
	l.KeyID = head.KeyID
	return l, nil
}

func verifySignature(key *ecdsa.PublicKey, input, encoded string) error {
	sig, err := b64.DecodeString(encoded)
	if err != nil || len(sig) != sigSize {
		return invalidf("malformed signature")
	}
	digest := sha256.Sum256([]byte(input))
	r, s := new(big.Int).SetBytes(sig[:sigSize/2]), new(big.Int).SetBytes(sig[sigSize/2:])
	if !ecdsa.Verify(key, digest[:], r, s) {
		return invalidf("signature does not match")
	}
	return nil
}

func decodeSegment(segment string, out any) error {
	raw, err := b64.DecodeString(segment)
	if err != nil {
		return invalidf("malformed segment")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return invalidf("malformed json: %v", err)
	}
	return nil
}

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}
