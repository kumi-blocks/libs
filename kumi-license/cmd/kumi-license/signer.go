package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"

	"github.com/kumi-blocks/libs/kumi-keys/go/awskms"
	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
	"github.com/kumi-blocks/libs/kumi-keys/go/keys/localkey"
	"github.com/kumi-blocks/libs/kumi-keys/go/keys/vaulttransit"
)

const (
	envSigningKey  = "LICENSE_SIGNING_KEY"
	envSigningRing = "LICENSE_SIGNING_RING"
	defaultRing    = "kumi-license"
)

type licenseSigner struct {
	kid       string
	publicKey *ecdsa.PublicKey
	sign      func(ctx context.Context, input []byte) ([]byte, error)
}

func (s *licenseSigner) KeyID() string { return s.kid }

func (s *licenseSigner) Sign(ctx context.Context, input []byte) ([]byte, error) {
	return s.sign(ctx, input)
}

var factories = []keys.Factory{localkey.Factory{}, vaulttransit.Factory{}, awskms.Factory{}}

func openSigner(ctx context.Context, lookup func(string) (string, bool), ensureRing bool) (*licenseSigner, error) {
	if pemKey, ok := lookup(envSigningKey); ok && pemKey != "" {
		return newEnvSigner([]byte(pemKey))
	}
	if provider, ok := lookup("KEYS_PROVIDER"); !ok || provider == "" {
		return nil, fmt.Errorf("set %s or KEYS_PROVIDER to choose the license signing key", envSigningKey)
	}
	cfg, err := keys.ConfigFromLookup(lookup)
	if err != nil {
		return nil, err
	}
	ring := defaultRing
	if v, ok := lookup(envSigningRing); ok && v != "" {
		ring = v
	}
	return newKeysSigner(ctx, cfg, ring, ensureRing)
}

func newEnvSigner(raw []byte) (*licenseSigner, error) {
	key, err := parsePrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", envSigningKey, err)
	}
	kid, err := keys.BuildKeyID(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	sign := func(_ context.Context, input []byte) ([]byte, error) {
		digest := sha256.Sum256(input)
		r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
		if err != nil {
			return nil, err
		}
		return keys.EncodeES256Signature(r, s)
	}
	return &licenseSigner{kid: kid, publicKey: &key.PublicKey, sign: sign}, nil
}

func parsePrivateKey(raw []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("not a PEM private key")
	}
	if key, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		return checkCurve(key)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("want an EC P-256 key, got %T", parsed)
	}
	return checkCurve(key)
}

func checkCurve(key *ecdsa.PrivateKey) (*ecdsa.PrivateKey, error) {
	if key.Curve != elliptic.P256() {
		return nil, errors.New("want an EC P-256 key")
	}
	return key, nil
}

func newKeysSigner(ctx context.Context, cfg keys.Config, ring string, ensureRing bool) (*licenseSigner, error) {
	backend, err := openBackend(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if ensureRing {
		if ensureErr := backend.EnsureRing(ctx, ring, keys.ES256); ensureErr != nil {
			return nil, ensureErr
		}
	}
	versions, err := backend.ListVersions(ctx, ring)
	if err != nil {
		return nil, err
	}
	if len(versions) == 0 {
		return nil, fmt.Errorf("ring %q has no signing key", ring)
	}
	latest := slices.MaxFunc(versions, func(a, b keys.SigningKeyVersion) int { return a.CreatedAt.Compare(b.CreatedAt) })
	pub, ok := latest.PublicKey.(*ecdsa.PublicKey)
	if !ok || latest.Algorithm != keys.ES256 {
		return nil, fmt.Errorf("ring %q key %s is not ES256", ring, latest.KID)
	}
	sign := func(ctx context.Context, input []byte) ([]byte, error) {
		return backend.Sign(ctx, ring, latest.KID, input)
	}
	return &licenseSigner{kid: latest.KID, publicKey: pub, sign: sign}, nil
}

func openBackend(ctx context.Context, cfg keys.Config) (keys.Backend, error) {
	for _, f := range factories {
		if f.Name() == cfg.Provider {
			return f.Open(ctx, cfg)
		}
	}
	return nil, fmt.Errorf("no key provider %q", cfg.Provider)
}
