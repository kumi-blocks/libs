package vaulttransit

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
)

const (
	ProviderName     = "vault"
	DefaultTimeout   = 5 * time.Second
	DefaultRefresh   = 30 * time.Second
	maxResponseBytes = 1 << 20
	dataKeyBits      = 256
	typeECDSAP256    = "ecdsa-p256"
	typeEd25519      = "ed25519"
	typeAES256       = "aes256-gcm96"
)

var (
	namePattern       = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	ciphertextPattern = regexp.MustCompile(`^vault:v([1-9][0-9]*):`)
)

type Factory struct{}

func (Factory) Name() string { return ProviderName }

func (Factory) Open(_ context.Context, cfg keys.Config) (keys.Backend, error) {
	return New(cfg.Vault)
}

type Backend struct {
	base    *url.URL
	token   string
	mount   string
	client  *http.Client
	refresh time.Duration
	now     func() time.Time
	mu      sync.Mutex
	keyInfo map[string]cachedKey
}

type cachedKey struct {
	info     keyInfo
	loadedAt time.Time
}

type keyInfo struct {
	keyType  string
	latest   int
	versions []keys.SigningKeyVersion
	numbers  map[string]int
}

var _ keys.Backend = (*Backend)(nil)

func New(cfg keys.VaultConfig) (*Backend, error) {
	if cfg.Address == "" || cfg.Token == "" {
		return nil, keys.Rejectf("KEYS_VAULT_ADDRESS and KEYS_VAULT_TOKEN are required with KEYS_PROVIDER=vault")
	}
	base, err := url.Parse(strings.TrimSuffix(cfg.Address, "/"))
	if err != nil || base.Scheme == "" || base.Host == "" {
		return nil, keys.Rejectf("KEYS_VAULT_ADDRESS is not a URL")
	}
	mount := cfg.TransitMount
	if mount == "" {
		mount = "transit"
	}
	return &Backend{
		base:    base,
		token:   cfg.Token,
		mount:   mount,
		client:  &http.Client{Timeout: DefaultTimeout},
		refresh: DefaultRefresh,
		now:     time.Now,
		keyInfo: map[string]cachedKey{},
	}, nil
}

func (b *Backend) Name() string { return ProviderName }

func (b *Backend) GenerateDataKey(ctx context.Context, keyRef string, aad []byte) ([]byte, []byte, error) {
	var out struct {
		Data struct {
			Plaintext  string `json:"plaintext"`
			Ciphertext string `json:"ciphertext"`
		} `json:"data"`
	}
	body := map[string]any{"context": base64.StdEncoding.EncodeToString(aad), "bits": dataKeyBits}
	if err := b.call(ctx, http.MethodPost, []string{"datakey", "plaintext", keyRef}, body, &out); err != nil {
		return nil, nil, err
	}
	dek, err := base64.StdEncoding.DecodeString(out.Data.Plaintext)
	if err != nil || !ciphertextPattern.MatchString(out.Data.Ciphertext) {
		return nil, nil, keys.Rejectf("vault datakey answered an unexpected body")
	}
	return dek, []byte(out.Data.Ciphertext), nil
}

func (b *Backend) UnwrapDataKey(ctx context.Context, keyRef string, wrapped, aad []byte) ([]byte, error) {
	if !ciphertextPattern.Match(wrapped) {
		return nil, keys.ErrInvalidCiphertext
	}
	var out struct {
		Data struct {
			Plaintext string `json:"plaintext"`
		} `json:"data"`
	}
	body := map[string]any{"ciphertext": string(wrapped), "context": base64.StdEncoding.EncodeToString(aad)}
	if err := b.call(ctx, http.MethodPost, []string{"decrypt", keyRef}, body, &out); err != nil {
		var status *statusError
		if errors.As(err, &status) && status.code == http.StatusBadRequest {
			return nil, fmt.Errorf("keys: vault could not open the data key: %w", keys.ErrInvalidCiphertext)
		}
		return nil, err
	}
	dek, err := base64.StdEncoding.DecodeString(out.Data.Plaintext)
	if err != nil {
		return nil, keys.Rejectf("vault decrypt answered an unexpected body")
	}
	return dek, nil
}

func (b *Backend) IsCurrentDataKey(keyRef string, wrapped []byte) bool {
	m := ciphertextPattern.FindSubmatch(wrapped)
	if m == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), DefaultTimeout)
	defer cancel()
	info, err := b.loadKey(ctx, keyRef, false)
	if err != nil {
		return false
	}
	version, _ := strconv.Atoi(string(m[1]))
	return version == info.latest
}

func (b *Backend) EnsureRing(ctx context.Context, ring string, alg keys.Algorithm) error {
	want, err := buildKeyType(alg)
	if err != nil {
		return err
	}
	info, err := b.loadKey(ctx, ring, true)
	if errors.Is(err, errKeyNotFound) {
		if err = b.call(ctx, http.MethodPost, []string{"keys", ring}, map[string]any{"type": want}, nil); err != nil {
			return err
		}
		_, err = b.loadKey(ctx, ring, true)
		return err
	}
	if err != nil {
		return err
	}
	if info.keyType != want {
		return keys.Rejectf("vault key %q is %s, want %s", ring, info.keyType, want)
	}
	return nil
}

func (b *Backend) ListVersions(ctx context.Context, ring string) ([]keys.SigningKeyVersion, error) {
	info, err := b.loadSigningKey(ctx, ring, false)
	if err != nil {
		return nil, err
	}
	return append([]keys.SigningKeyVersion(nil), info.versions...), nil
}

func (b *Backend) Rotate(ctx context.Context, ring string) (keys.SigningKeyVersion, error) {
	if _, err := b.loadSigningKey(ctx, ring, true); err != nil {
		return keys.SigningKeyVersion{}, err
	}
	if err := b.call(ctx, http.MethodPost, []string{"keys", ring, "rotate"}, map[string]any{}, nil); err != nil {
		return keys.SigningKeyVersion{}, err
	}
	info, err := b.loadSigningKey(ctx, ring, true)
	if err != nil {
		return keys.SigningKeyVersion{}, err
	}
	return info.versions[len(info.versions)-1], nil
}

func (b *Backend) Sign(ctx context.Context, ring, kid string, signingInput []byte) ([]byte, error) {
	info, err := b.loadSigningKey(ctx, ring, false)
	if err != nil {
		return nil, err
	}
	version, ok := info.numbers[kid]
	if !ok {
		if info, err = b.loadSigningKey(ctx, ring, true); err != nil {
			return nil, err
		}
		if version, ok = info.numbers[kid]; !ok {
			return nil, keys.Rejectf("vault key %q has no version with kid %q", ring, kid)
		}
	}
	body := map[string]any{"input": base64.StdEncoding.EncodeToString(signingInput), "key_version": version}
	if info.keyType == typeECDSAP256 {
		body["hash_algorithm"] = "sha2-256"
	}
	var out struct {
		Data struct {
			Signature string `json:"signature"`
		} `json:"data"`
	}
	if err := b.call(ctx, http.MethodPost, []string{"sign", ring}, body, &out); err != nil {
		return nil, err
	}
	return decodeSignature(info.keyType, out.Data.Signature)
}

func decodeSignature(keyType, signature string) ([]byte, error) {
	loc := ciphertextPattern.FindStringIndex(signature)
	if loc == nil {
		return nil, keys.Rejectf("vault sign answered an unexpected signature")
	}
	raw, err := base64.StdEncoding.DecodeString(signature[loc[1]:])
	if err != nil {
		return nil, keys.Rejectf("vault signature is not base64")
	}
	if keyType == typeEd25519 {
		if len(raw) != ed25519.SignatureSize {
			return nil, keys.Rejectf("vault Ed25519 signature has %d bytes", len(raw))
		}
		return raw, nil
	}
	return keys.ConvertES256SignatureFromDER(raw)
}

var errKeyNotFound = keys.Rejectf("vault key does not exist")

func (b *Backend) loadSigningKey(ctx context.Context, ring string, fresh bool) (keyInfo, error) {
	info, err := b.loadKey(ctx, ring, fresh)
	if err != nil {
		return keyInfo{}, err
	}
	if info.keyType != typeECDSAP256 && info.keyType != typeEd25519 {
		return keyInfo{}, keys.Rejectf("vault key %q is %s, not a signing key", ring, info.keyType)
	}
	if len(info.versions) == 0 {
		return keyInfo{}, keys.Rejectf("vault key %q has no readable version", ring)
	}
	return info, nil
}

func (b *Backend) loadKey(ctx context.Context, name string, fresh bool) (keyInfo, error) {
	b.mu.Lock()
	hit, ok := b.keyInfo[name]
	b.mu.Unlock()
	if ok && !fresh && b.now().Sub(hit.loadedAt) < b.refresh {
		return hit.info, nil
	}
	info, err := b.readKey(ctx, name)
	if err != nil {
		return keyInfo{}, err
	}
	b.mu.Lock()
	b.keyInfo[name] = cachedKey{info: info, loadedAt: b.now()}
	b.mu.Unlock()
	return info, nil
}

type keyResponse struct {
	Data struct {
		Type          string                     `json:"type"`
		LatestVersion int                        `json:"latest_version"`
		Keys          map[string]json.RawMessage `json:"keys"`
	} `json:"data"`
}

type versionResponse struct {
	PublicKey    string    `json:"public_key"`
	CreationTime time.Time `json:"creation_time"`
}

func (b *Backend) readKey(ctx context.Context, name string) (keyInfo, error) {
	var out keyResponse
	err := b.call(ctx, http.MethodGet, []string{"keys", name}, nil, &out)
	var status *statusError
	if errors.As(err, &status) && status.code == http.StatusNotFound {
		return keyInfo{}, fmt.Errorf("%w: %q", errKeyNotFound, name)
	}
	if err != nil {
		return keyInfo{}, err
	}
	info := keyInfo{keyType: out.Data.Type, latest: out.Data.LatestVersion, numbers: map[string]int{}}
	if info.keyType != typeECDSAP256 && info.keyType != typeEd25519 {
		return info, nil
	}
	for number, raw := range out.Data.Keys {
		v, err := parseVersion(info.keyType, raw)
		if err != nil {
			return keyInfo{}, keys.Rejectf("vault key %q v%s: %v", name, number, err)
		}
		n, err := strconv.Atoi(number)
		if err != nil {
			return keyInfo{}, keys.Rejectf("vault key %q answered version %q", name, number)
		}
		info.numbers[v.KID] = n
		info.versions = append(info.versions, v)
	}
	sort.Slice(info.versions, func(i, j int) bool {
		return info.numbers[info.versions[i].KID] < info.numbers[info.versions[j].KID]
	})
	return info, nil
}

func parseVersion(keyType string, raw json.RawMessage) (keys.SigningKeyVersion, error) {
	var v versionResponse
	if err := json.Unmarshal(raw, &v); err != nil {
		return keys.SigningKeyVersion{}, errors.New("unexpected version body")
	}
	pub, err := parsePublicKey(keyType, v.PublicKey)
	if err != nil {
		return keys.SigningKeyVersion{}, err
	}
	alg, err := keys.ReadAlgorithm(pub)
	if err != nil {
		return keys.SigningKeyVersion{}, err
	}
	kid, err := keys.BuildKeyID(pub)
	if err != nil {
		return keys.SigningKeyVersion{}, err
	}
	return keys.SigningKeyVersion{KID: kid, Algorithm: alg, PublicKey: pub, CreatedAt: v.CreationTime.UTC()}, nil
}

func parsePublicKey(keyType, encoded string) (crypto.PublicKey, error) {
	if keyType == typeEd25519 {
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, errors.New("bad Ed25519 public key")
		}
		return ed25519.PublicKey(raw), nil
	}
	block, _ := pem.Decode([]byte(encoded))
	if block == nil {
		return nil, errors.New("public key is not PEM")
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, errors.New("public key is not PKIX")
	}
	return pub, nil
}

func buildKeyType(alg keys.Algorithm) (string, error) {
	switch alg {
	case keys.ES256:
		return typeECDSAP256, nil
	case keys.EdDSA:
		return typeEd25519, nil
	default:
		return "", keys.Rejectf("vault does not sign with %q", alg)
	}
}

type statusError struct {
	operation string
	code      int
}

func (e *statusError) Error() string {
	return fmt.Sprintf("vault %s answered %d", e.operation, e.code)
}

func (b *Backend) call(ctx context.Context, method string, path []string, body, out any) error {
	for _, segment := range path {
		if !namePattern.MatchString(segment) {
			return keys.Rejectf("vault path segment %q is not valid", segment)
		}
	}
	operation := path[0]
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return keys.Rejectf("encode vault %s request", operation)
		}
		reader = bytes.NewReader(payload)
	}
	endpoint := b.base.JoinPath(append([]string{"v1", b.mount}, path...)...)
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), reader)
	if err != nil {
		return keys.Rejectf("build vault %s request", operation)
	}
	req.Header.Set("X-Vault-Token", b.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return keys.Unavailablef("vault %s: %v", operation, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return keys.Unavailablef("read vault %s answer: %v", operation, err)
	}
	if err := classifyStatus(operation, resp.StatusCode); err != nil {
		return err
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return keys.Rejectf("decode vault %s answer", operation)
	}
	return nil
}

func classifyStatus(operation string, code int) error {
	switch {
	case code >= 200 && code < 300:
		return nil
	case code == http.StatusTooManyRequests || code >= 500:
		return fmt.Errorf("keys: %w: %w", &statusError{operation: operation, code: code}, keys.ErrUnavailable)
	default:
		return fmt.Errorf("keys: %w: %w", &statusError{operation: operation, code: code}, keys.ErrRejected)
	}
}
