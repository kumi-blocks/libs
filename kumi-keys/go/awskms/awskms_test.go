package awskms

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/aws/smithy-go"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
)

type simulatedKey struct {
	spec      types.KeySpec
	symmetric []byte
	ecdsa     *ecdsa.PrivateKey
	ed25519   ed25519.PrivateKey
}

type simulatedKMS struct {
	mu       sync.Mutex
	keys     map[string]*simulatedKey
	aliases  map[string]string
	created  map[string]time.Time
	pageSize int
	fail     error
	calls    map[string]int
}

func newSimulatedKMS() *simulatedKMS {
	return &simulatedKMS{keys: map[string]*simulatedKey{}, aliases: map[string]string{}, created: map[string]time.Time{}, pageSize: 2, calls: map[string]int{}}
}

func (s *simulatedKMS) addSymmetricKey(alias string) {
	id := s.newKeyID()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	s.keys[id] = &simulatedKey{spec: types.KeySpecSymmetricDefault, symmetric: key}
	s.aliases[alias] = id
}

func (s *simulatedKMS) newKeyID() string {
	return fmt.Sprintf("00000000-0000-0000-0000-%012d", len(s.keys)+1)
}

func (s *simulatedKMS) record(op string) error {
	s.calls[op]++
	return s.fail
}

func (s *simulatedKMS) find(keyID *string) (string, *simulatedKey, error) {
	id := aws.ToString(keyID)
	if target, ok := s.aliases[id]; ok {
		id = target
	}
	key, ok := s.keys[id]
	if !ok {
		return "", nil, &smithy.GenericAPIError{Code: "NotFoundException", Message: "no key"}
	}
	return id, key, nil
}

func buildAAD(ctx map[string]string) []byte {
	names := make([]string, 0, len(ctx))
	for k := range ctx {
		names = append(names, k)
	}
	sort.Strings(names)
	var b bytes.Buffer
	for _, k := range names {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(ctx[k])
		b.WriteByte(';')
	}
	return b.Bytes()
}

func (s *simulatedKMS) GenerateDataKey(_ context.Context, in *kms.GenerateDataKeyInput, _ ...func(*kms.Options)) (*kms.GenerateDataKeyOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.record("GenerateDataKey"); err != nil {
		return nil, err
	}
	id, key, err := s.find(in.KeyId)
	if err != nil {
		return nil, err
	}
	dek := make([]byte, 32)
	_, _ = rand.Read(dek)
	block, _ := aes.NewCipher(key.symmetric)
	aead, _ := cipher.NewGCM(block)
	nonce := make([]byte, aead.NonceSize())
	_, _ = rand.Read(nonce)
	blob := append([]byte(id+"|"), nonce...)
	blob = aead.Seal(blob, nonce, dek, buildAAD(in.EncryptionContext))
	return &kms.GenerateDataKeyOutput{Plaintext: dek, CiphertextBlob: blob, KeyId: aws.String(id)}, nil
}

func (s *simulatedKMS) Decrypt(_ context.Context, in *kms.DecryptInput, _ ...func(*kms.Options)) (*kms.DecryptOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.record("Decrypt"); err != nil {
		return nil, err
	}
	wantID, key, err := s.find(in.KeyId)
	if err != nil {
		return nil, err
	}
	id, rest, ok := bytes.Cut(in.CiphertextBlob, []byte("|"))
	if !ok {
		return nil, &smithy.GenericAPIError{Code: "InvalidCiphertextException"}
	}
	if string(id) != wantID {
		return nil, &smithy.GenericAPIError{Code: "IncorrectKeyException"}
	}
	block, _ := aes.NewCipher(key.symmetric)
	aead, _ := cipher.NewGCM(block)
	if len(rest) < aead.NonceSize() {
		return nil, &smithy.GenericAPIError{Code: "InvalidCiphertextException"}
	}
	dek, err := aead.Open(nil, rest[:aead.NonceSize()], rest[aead.NonceSize():], buildAAD(in.EncryptionContext))
	if err != nil {
		return nil, &smithy.GenericAPIError{Code: "InvalidCiphertextException"}
	}
	return &kms.DecryptOutput{Plaintext: dek}, nil
}

func (s *simulatedKMS) CreateKey(_ context.Context, in *kms.CreateKeyInput, _ ...func(*kms.Options)) (*kms.CreateKeyOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.record("CreateKey"); err != nil {
		return nil, err
	}
	key := &simulatedKey{spec: in.KeySpec}
	switch in.KeySpec {
	case types.KeySpecEccNistP256:
		key.ecdsa, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case types.KeySpecEccNistEdwards25519:
		_, key.ed25519, _ = ed25519.GenerateKey(rand.Reader)
	default:
		return nil, &smithy.GenericAPIError{Code: "ValidationException"}
	}
	id := s.newKeyID()
	s.keys[id] = key
	return &kms.CreateKeyOutput{KeyMetadata: &types.KeyMetadata{KeyId: aws.String(id)}}, nil
}

func (s *simulatedKMS) CreateAlias(_ context.Context, in *kms.CreateAliasInput, _ ...func(*kms.Options)) (*kms.CreateAliasOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.record("CreateAlias"); err != nil {
		return nil, err
	}
	name := aws.ToString(in.AliasName)
	if _, ok := s.aliases[name]; ok {
		return nil, &smithy.GenericAPIError{Code: "AlreadyExistsException"}
	}
	s.aliases[name] = aws.ToString(in.TargetKeyId)
	s.created[name] = time.Unix(int64(1_700_000_000+len(s.created)), 0)
	return &kms.CreateAliasOutput{}, nil
}

func (s *simulatedKMS) ListAliases(_ context.Context, in *kms.ListAliasesInput, _ ...func(*kms.Options)) (*kms.ListAliasesOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.record("ListAliases"); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(s.aliases))
	for name := range s.aliases {
		names = append(names, name)
	}
	sort.Strings(names)
	start := 0
	if in.Marker != nil {
		start, _ = strconv.Atoi(*in.Marker)
	}
	end := min(start+s.pageSize, len(names))
	out := &kms.ListAliasesOutput{}
	for _, name := range names[start:end] {
		created := s.created[name]
		out.Aliases = append(out.Aliases, types.AliasListEntry{AliasName: aws.String(name), TargetKeyId: aws.String(s.aliases[name]), CreationDate: &created})
	}
	if end < len(names) {
		out.Truncated = true
		out.NextMarker = aws.String(fmt.Sprint(end))
	}
	return out, nil
}

func (s *simulatedKMS) GetPublicKey(_ context.Context, in *kms.GetPublicKeyInput, _ ...func(*kms.Options)) (*kms.GetPublicKeyOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.record("GetPublicKey"); err != nil {
		return nil, err
	}
	_, key, err := s.find(in.KeyId)
	if err != nil {
		return nil, err
	}
	var der []byte
	switch key.spec {
	case types.KeySpecEccNistP256:
		der, _ = x509.MarshalPKIXPublicKey(&key.ecdsa.PublicKey)
	case types.KeySpecEccNistEdwards25519:
		der, _ = x509.MarshalPKIXPublicKey(key.ed25519.Public())
	default:
		return nil, &smithy.GenericAPIError{Code: "UnsupportedOperationException"}
	}
	return &kms.GetPublicKeyOutput{PublicKey: der, KeySpec: key.spec}, nil
}

func (s *simulatedKMS) Sign(_ context.Context, in *kms.SignInput, _ ...func(*kms.Options)) (*kms.SignOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.record("Sign"); err != nil {
		return nil, err
	}
	_, key, err := s.find(in.KeyId)
	if err != nil {
		return nil, err
	}
	switch {
	case key.spec == types.KeySpecEccNistP256 && in.SigningAlgorithm == types.SigningAlgorithmSpecEcdsaSha256 && in.MessageType == types.MessageTypeDigest:
		der, signErr := ecdsa.SignASN1(rand.Reader, key.ecdsa, in.Message)
		return &kms.SignOutput{Signature: der}, signErr
	case key.spec == types.KeySpecEccNistEdwards25519 && in.SigningAlgorithm == types.SigningAlgorithmSpecEd25519Sha512 && in.MessageType == types.MessageTypeRaw:
		return &kms.SignOutput{Signature: ed25519.Sign(key.ed25519, in.Message)}, nil
	default:
		return nil, &smithy.GenericAPIError{Code: "InvalidKeyUsageException"}
	}
}

func newTestKeys(t *testing.T) (*keys.Keys, *simulatedKMS, *Backend) {
	t.Helper()
	sim := newSimulatedKMS()
	sim.addSymmetricKey("alias/kumi/test-secrets")
	backend := New(sim)
	k, err := keys.New(backend, keys.Config{CipherKey: "test-secrets", DEKCacheTTL: 0})
	if err != nil {
		t.Fatal(err)
	}
	return k, sim, backend
}

func TestCipherSealsAndOpensThroughKMSWithTheContextBound(t *testing.T) {
	k, sim, _ := newTestKeys(t)
	ctx := context.Background()
	c := keys.CipherContext{Purpose: "webhook-secret", TenantID: "t1"}
	sealed, err := k.Cipher().Encrypt(ctx, c, []byte("whsec_abc"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sealed, "kk1.aws.") {
		t.Fatalf("ciphertext %q is not an aws envelope", sealed)
	}
	if k.Cipher().NeedsRewrap(sealed) {
		t.Fatal("a fresh envelope asks for a rewrap")
	}
	plain, err := k.Cipher().Decrypt(ctx, c, sealed)
	if err != nil || string(plain) != "whsec_abc" {
		t.Fatalf("Decrypt = %q, %v", plain, err)
	}
	_, err = k.Cipher().Decrypt(ctx, keys.CipherContext{Purpose: "webhook-secret", TenantID: "t2"}, sealed)
	if !errors.Is(err, keys.ErrInvalidCiphertext) {
		t.Fatalf("another tenant got %v, want ErrInvalidCiphertext", err)
	}
	if sim.calls["Decrypt"] != 2 {
		t.Fatalf("Decrypt calls = %d", sim.calls["Decrypt"])
	}
}

func TestDataKeyCallsMapTheProviderErrors(t *testing.T) {
	_, sim, backend := newTestKeys(t)
	ctx := context.Background()
	cases := map[string]struct {
		err  error
		want error
	}{
		"throttled":      {&smithy.GenericAPIError{Code: "ThrottlingException"}, keys.ErrUnavailable},
		"internal":       {&smithy.GenericAPIError{Code: "KMSInternalException"}, keys.ErrUnavailable},
		"network":        {errors.New("dial tcp: connection refused"), keys.ErrUnavailable},
		"access denied":  {&smithy.GenericAPIError{Code: "AccessDeniedException"}, keys.ErrRejected},
		"bad ciphertext": {&smithy.GenericAPIError{Code: "InvalidCiphertextException"}, keys.ErrInvalidCiphertext},
	}
	for name, tc := range cases {
		sim.fail = tc.err
		if _, _, err := backend.GenerateDataKey(ctx, "test-secrets", []byte("aad")); !errors.Is(err, tc.want) {
			t.Errorf("%s: GenerateDataKey = %v, want %v", name, err, tc.want)
		}
		if _, err := backend.UnwrapDataKey(ctx, "test-secrets", []byte("x"), []byte("aad")); !errors.Is(err, tc.want) {
			t.Errorf("%s: UnwrapDataKey = %v, want %v", name, err, tc.want)
		}
	}
	sim.fail = nil
	if _, err := backend.UnwrapDataKey(ctx, "test-secrets", nil, nil); !errors.Is(err, keys.ErrInvalidCiphertext) {
		t.Errorf("empty blob = %v", err)
	}
	if _, _, err := backend.GenerateDataKey(ctx, "missing", nil); !errors.Is(err, keys.ErrRejected) {
		t.Errorf("missing key = %v", err)
	}
}

func TestResolveKeyIDKeepsExplicitReferences(t *testing.T) {
	cases := map[string]string{
		"nagare-webhook-secrets":                        "alias/kumi/nagare-webhook-secrets",
		"alias/custom":                                  "alias/custom",
		"arn:aws:kms:us-east-1:111122223333:key/abc":    "arn:aws:kms:us-east-1:111122223333:key/abc",
		"1234abcd-12ab-34cd-56ef-1234567890ab":          "1234abcd-12ab-34cd-56ef-1234567890ab",
		"mrk-1234abcd12ab34cd56ef1234567890ab":          "mrk-1234abcd12ab34cd56ef1234567890ab",
		"not-a-key-id-but-has-36-chars-and-four-dashes": "alias/kumi/not-a-key-id-but-has-36-chars-and-four-dashes",
	}
	for in, want := range cases {
		if got := resolveKeyID(in); got != want {
			t.Errorf("resolveKeyID(%q) = %q, want %q", in, got, want)
		}
	}
}

func verifySignature(t *testing.T, v keys.SigningKeyVersion, input, sig []byte) {
	t.Helper()
	switch pub := v.PublicKey.(type) {
	case *ecdsa.PublicKey:
		if len(sig) != 64 {
			t.Fatalf("ES256 signature has %d bytes", len(sig))
		}
		digest := sha256.Sum256(input)
		if !ecdsa.Verify(pub, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
			t.Fatal("ES256 signature does not verify")
		}
	case ed25519.PublicKey:
		if !ed25519.Verify(pub, input, sig) {
			t.Fatal("EdDSA signature does not verify")
		}
	default:
		t.Fatalf("unexpected public key %T", pub)
	}
}

func TestSigningRingsRotateAndSignWithEveryVersion(t *testing.T) {
	for _, alg := range []keys.Algorithm{keys.ES256, keys.EdDSA} {
		t.Run(string(alg), func(t *testing.T) { checkRingLifecycle(t, alg) })
	}
}

func checkRingLifecycle(t *testing.T, alg keys.Algorithm) {
	t.Helper()
	_, sim, backend := newTestKeys(t)
	ctx := context.Background()
	if err := backend.EnsureRing(ctx, "token-signing", alg); err != nil {
		t.Fatal(err)
	}
	if err := backend.EnsureRing(ctx, "token-signing", alg); err != nil {
		t.Fatal(err)
	}
	if sim.calls["CreateKey"] != 1 {
		t.Fatalf("EnsureRing twice created %d keys", sim.calls["CreateKey"])
	}
	rotated, err := backend.Rotate(ctx, "token-signing")
	if err != nil {
		t.Fatal(err)
	}
	versions, err := backend.ListVersions(ctx, "token-signing")
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 || versions[1].KID != rotated.KID || versions[0].KID == rotated.KID {
		t.Fatalf("versions = %+v, rotated = %+v", versions, rotated)
	}
	if versions[0].Algorithm != alg || !versions[0].CreatedAt.Before(versions[1].CreatedAt) {
		t.Fatalf("versions = %+v", versions)
	}
	if _, ok := sim.aliases["alias/kumi/token-signing/v2"]; !ok {
		t.Fatal("rotation did not create the v2 alias")
	}
	input := []byte("header.payload")
	for _, v := range versions {
		sig, signErr := backend.Sign(ctx, "token-signing", v.KID, input)
		if signErr != nil {
			t.Fatal(signErr)
		}
		verifySignature(t, v, input, sig)
	}
}

func TestEnsureRingRefusesAnotherAlgorithmAndBadNames(t *testing.T) {
	_, _, backend := newTestKeys(t)
	ctx := context.Background()
	if err := backend.EnsureRing(ctx, "ring", keys.ES256); err != nil {
		t.Fatal(err)
	}
	if err := backend.EnsureRing(ctx, "ring", keys.EdDSA); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("EnsureRing with another algorithm = %v", err)
	}
	if err := backend.EnsureRing(ctx, "../ring", keys.ES256); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("EnsureRing with a bad name = %v", err)
	}
	if err := backend.EnsureRing(ctx, "ring", "RS256"); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("EnsureRing with RS256 = %v", err)
	}
}

func TestSignFindsAVersionCreatedElsewhereAndRefusesAnUnknownKID(t *testing.T) {
	_, sim, backend := newTestKeys(t)
	ctx := context.Background()
	if err := backend.EnsureRing(ctx, "ring", keys.ES256); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.ListVersions(ctx, "ring"); err != nil {
		t.Fatal(err)
	}
	other := New(sim)
	rotated, err := other.Rotate(ctx, "ring")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = backend.Sign(ctx, "ring", rotated.KID, []byte("x")); err != nil {
		t.Fatalf("Sign with a kid rotated by another instance = %v", err)
	}
	if _, err = backend.Sign(ctx, "ring", "unknown", []byte("x")); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("Sign with an unknown kid = %v", err)
	}
	if _, err = backend.ListVersions(ctx, "empty"); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("ListVersions of a missing ring = %v", err)
	}
	if _, err = backend.Rotate(ctx, "empty"); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("Rotate of a missing ring = %v", err)
	}
}

func TestListVersionsUsesTheCacheUntilTheRefresh(t *testing.T) {
	_, sim, backend := newTestKeys(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	backend.now = func() time.Time { return now }
	if err := backend.EnsureRing(ctx, "ring", keys.ES256); err != nil {
		t.Fatal(err)
	}
	before := sim.calls["ListAliases"]
	if _, err := backend.ListVersions(ctx, "ring"); err != nil {
		t.Fatal(err)
	}
	if sim.calls["ListAliases"] != before {
		t.Fatal("ListVersions inside the refresh window called KMS")
	}
	now = now.Add(DefaultRefresh)
	if _, err := backend.ListVersions(ctx, "ring"); err != nil {
		t.Fatal(err)
	}
	if sim.calls["ListAliases"] == before {
		t.Fatal("ListVersions after the refresh window did not call KMS")
	}
}

func TestSigningErrorsComeBackMapped(t *testing.T) {
	_, sim, backend := newTestKeys(t)
	ctx := context.Background()
	if err := backend.EnsureRing(ctx, "ring", keys.ES256); err != nil {
		t.Fatal(err)
	}
	versions, err := backend.ListVersions(ctx, "ring")
	if err != nil {
		t.Fatal(err)
	}
	sim.fail = &smithy.GenericAPIError{Code: "ThrottlingException"}
	if _, err = backend.Sign(ctx, "ring", versions[0].KID, []byte("x")); !errors.Is(err, keys.ErrUnavailable) {
		t.Fatalf("Sign = %v", err)
	}
	if _, err = backend.Rotate(ctx, "ring"); !errors.Is(err, keys.ErrUnavailable) {
		t.Fatalf("Rotate = %v", err)
	}
	if err = backend.EnsureRing(ctx, "other", keys.ES256); !errors.Is(err, keys.ErrUnavailable) {
		t.Fatalf("EnsureRing = %v", err)
	}
}

func TestFactoryNeedsARegion(t *testing.T) {
	if _, err := (Factory{}).Open(context.Background(), keys.Config{Provider: ProviderName}); !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("Open without a region = %v", err)
	}
	backend, err := (Factory{}).Open(context.Background(), keys.Config{Provider: ProviderName, AWS: keys.AWSConfig{Region: "us-east-1", Endpoint: "http://127.0.0.1:1"}})
	if err != nil {
		t.Fatal(err)
	}
	if backend.Name() != ProviderName || (Factory{}).Name() != ProviderName {
		t.Fatal("provider name mismatch")
	}
}
