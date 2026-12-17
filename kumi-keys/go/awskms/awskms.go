package awskms

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
)

const (
	ProviderName   = "aws"
	DefaultRefresh = 30 * time.Second
	aliasRoot      = "alias/kumi/"
	contextKey     = "kumi-keys-aad"
	maxDataKeySize = 32
)

var (
	ringPattern     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,100}$`)
	versionAliasExp = regexp.MustCompile(`/v([1-9][0-9]*)$`)
	keyIDPattern    = regexp.MustCompile(`^([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|mrk-[0-9a-f]{32})$`)
)

type API interface {
	GenerateDataKey(ctx context.Context, in *kms.GenerateDataKeyInput, opts ...func(*kms.Options)) (*kms.GenerateDataKeyOutput, error)
	Decrypt(ctx context.Context, in *kms.DecryptInput, opts ...func(*kms.Options)) (*kms.DecryptOutput, error)
	CreateKey(ctx context.Context, in *kms.CreateKeyInput, opts ...func(*kms.Options)) (*kms.CreateKeyOutput, error)
	CreateAlias(ctx context.Context, in *kms.CreateAliasInput, opts ...func(*kms.Options)) (*kms.CreateAliasOutput, error)
	ListAliases(ctx context.Context, in *kms.ListAliasesInput, opts ...func(*kms.Options)) (*kms.ListAliasesOutput, error)
	GetPublicKey(ctx context.Context, in *kms.GetPublicKeyInput, opts ...func(*kms.Options)) (*kms.GetPublicKeyOutput, error)
	Sign(ctx context.Context, in *kms.SignInput, opts ...func(*kms.Options)) (*kms.SignOutput, error)
}

type Factory struct{}

func (Factory) Name() string { return ProviderName }

func (Factory) Open(ctx context.Context, cfg keys.Config) (keys.Backend, error) {
	client, err := NewClient(ctx, cfg.AWS)
	if err != nil {
		return nil, err
	}
	return New(client), nil
}

func NewClient(ctx context.Context, cfg keys.AWSConfig) (*kms.Client, error) {
	if cfg.Region == "" {
		return nil, keys.Rejectf("KEYS_AWS_REGION is required with KEYS_PROVIDER=aws")
	}
	awsCfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(cfg.Region))
	if err != nil {
		return nil, keys.Rejectf("aws config: %v", err)
	}
	return kms.NewFromConfig(awsCfg, func(o *kms.Options) {
		if cfg.Endpoint != "" {
			o.BaseEndpoint = aws.String(cfg.Endpoint)
		}
	}), nil
}

type Backend struct {
	client  API
	refresh time.Duration
	now     func() time.Time
	mu      sync.Mutex
	rings   map[string]cachedRing
}

type cachedRing struct {
	info     ringInfo
	loadedAt time.Time
}

type ringInfo struct {
	spec     types.KeySpec
	latest   int
	versions []keys.SigningKeyVersion
	aliases  map[string]string
}

var _ keys.Backend = (*Backend)(nil)

func New(client API) *Backend {
	return &Backend{client: client, refresh: DefaultRefresh, now: time.Now, rings: map[string]cachedRing{}}
}

func (b *Backend) Name() string { return ProviderName }

func (b *Backend) GenerateDataKey(ctx context.Context, keyRef string, aad []byte) ([]byte, []byte, error) {
	out, err := b.client.GenerateDataKey(ctx, &kms.GenerateDataKeyInput{
		KeyId:             aws.String(resolveKeyID(keyRef)),
		KeySpec:           types.DataKeySpecAes256,
		EncryptionContext: buildEncryptionContext(aad),
	})
	if err != nil {
		return nil, nil, mapError("generate data key", err)
	}
	if len(out.Plaintext) != maxDataKeySize || len(out.CiphertextBlob) == 0 {
		return nil, nil, keys.Rejectf("aws kms generate data key answered an unexpected body")
	}
	return out.Plaintext, out.CiphertextBlob, nil
}

func (b *Backend) UnwrapDataKey(ctx context.Context, keyRef string, wrapped, aad []byte) ([]byte, error) {
	if len(wrapped) == 0 {
		return nil, keys.ErrInvalidCiphertext
	}
	out, err := b.client.Decrypt(ctx, &kms.DecryptInput{
		CiphertextBlob:    wrapped,
		KeyId:             aws.String(resolveKeyID(keyRef)),
		EncryptionContext: buildEncryptionContext(aad),
	})
	if err != nil {
		return nil, mapError("decrypt", err)
	}
	if len(out.Plaintext) != maxDataKeySize {
		return nil, keys.Rejectf("aws kms decrypt answered an unexpected body")
	}
	return out.Plaintext, nil
}

// IsCurrentDataKey is always true: KMS rotates the backing key of a symmetric key in place and decrypts the older
// blobs on its own, so only a change of KEYS_CIPHER_KEY or provider asks the envelope for a rewrap.
func (b *Backend) IsCurrentDataKey(string, []byte) bool {
	return true
}

func (b *Backend) EnsureRing(ctx context.Context, ring string, alg keys.Algorithm) error {
	want, err := buildKeySpec(alg)
	if err != nil {
		return err
	}
	info, err := b.loadRing(ctx, ring, true)
	if err != nil {
		return err
	}
	if info.latest == 0 {
		if err = b.createVersion(ctx, ring, 1, want); err != nil {
			return err
		}
		_, err = b.loadRing(ctx, ring, true)
		return err
	}
	if info.spec != want {
		return keys.Rejectf("aws kms ring %q is %s, want %s", ring, info.spec, want)
	}
	return nil
}

func (b *Backend) ListVersions(ctx context.Context, ring string) ([]keys.SigningKeyVersion, error) {
	info, err := b.loadSigningRing(ctx, ring, false)
	if err != nil {
		return nil, err
	}
	return append([]keys.SigningKeyVersion(nil), info.versions...), nil
}

func (b *Backend) Rotate(ctx context.Context, ring string) (keys.SigningKeyVersion, error) {
	info, err := b.loadSigningRing(ctx, ring, true)
	if err != nil {
		return keys.SigningKeyVersion{}, err
	}
	if err = b.createVersion(ctx, ring, info.latest+1, info.spec); err != nil {
		return keys.SigningKeyVersion{}, err
	}
	if info, err = b.loadSigningRing(ctx, ring, true); err != nil {
		return keys.SigningKeyVersion{}, err
	}
	return info.versions[len(info.versions)-1], nil
}

func (b *Backend) Sign(ctx context.Context, ring, kid string, signingInput []byte) ([]byte, error) {
	info, err := b.loadSigningRing(ctx, ring, false)
	if err != nil {
		return nil, err
	}
	alias, ok := info.aliases[kid]
	if !ok {
		if info, err = b.loadSigningRing(ctx, ring, true); err != nil {
			return nil, err
		}
		if alias, ok = info.aliases[kid]; !ok {
			return nil, keys.Rejectf("aws kms ring %q has no version with kid %q", ring, kid)
		}
	}
	in := &kms.SignInput{KeyId: aws.String(alias)}
	if info.spec == types.KeySpecEccNistEdwards25519 {
		in.Message, in.MessageType, in.SigningAlgorithm = signingInput, types.MessageTypeRaw, types.SigningAlgorithmSpecEd25519Sha512
	} else {
		digest := sha256.Sum256(signingInput)
		in.Message, in.MessageType, in.SigningAlgorithm = digest[:], types.MessageTypeDigest, types.SigningAlgorithmSpecEcdsaSha256
	}
	out, err := b.client.Sign(ctx, in)
	if err != nil {
		return nil, mapError("sign", err)
	}
	if info.spec == types.KeySpecEccNistEdwards25519 {
		if len(out.Signature) != ed25519.SignatureSize {
			return nil, keys.Rejectf("aws kms Ed25519 signature has %d bytes", len(out.Signature))
		}
		return out.Signature, nil
	}
	return keys.ConvertES256SignatureFromDER(out.Signature)
}

func (b *Backend) createVersion(ctx context.Context, ring string, version int, spec types.KeySpec) error {
	created, err := b.client.CreateKey(ctx, &kms.CreateKeyInput{
		KeySpec:     spec,
		KeyUsage:    types.KeyUsageTypeSignVerify,
		Description: aws.String(fmt.Sprintf("kumi-keys signing ring %s v%d", ring, version)),
	})
	if err != nil {
		return mapError("create key", err)
	}
	if created.KeyMetadata == nil || created.KeyMetadata.KeyId == nil {
		return keys.Rejectf("aws kms create key answered no key id")
	}
	_, err = b.client.CreateAlias(ctx, &kms.CreateAliasInput{
		AliasName:   aws.String(buildVersionAlias(ring, version)),
		TargetKeyId: created.KeyMetadata.KeyId,
	})
	if err != nil {
		return mapError("create alias", err)
	}
	return nil
}

func (b *Backend) loadSigningRing(ctx context.Context, ring string, fresh bool) (ringInfo, error) {
	info, err := b.loadRing(ctx, ring, fresh)
	if err != nil {
		return ringInfo{}, err
	}
	if info.latest == 0 {
		return ringInfo{}, keys.Rejectf("aws kms ring %q has no version", ring)
	}
	return info, nil
}

func (b *Backend) loadRing(ctx context.Context, ring string, fresh bool) (ringInfo, error) {
	if !ringPattern.MatchString(ring) {
		return ringInfo{}, keys.Rejectf("signing ring %q is not a valid alias segment", ring)
	}
	now := b.now()
	if !fresh {
		b.mu.Lock()
		hit, ok := b.rings[ring]
		b.mu.Unlock()
		if ok && now.Sub(hit.loadedAt) < b.refresh {
			return hit.info, nil
		}
	}
	info, err := b.readRing(ctx, ring)
	if err != nil {
		return ringInfo{}, err
	}
	if info.latest > 0 {
		b.mu.Lock()
		b.rings[ring] = cachedRing{info: info, loadedAt: now}
		b.mu.Unlock()
	}
	return info, nil
}

type versionAlias struct {
	number    int
	name      string
	createdAt time.Time
}

func (b *Backend) readRing(ctx context.Context, ring string) (ringInfo, error) {
	found, err := b.listVersionAliases(ctx, ring)
	if err != nil {
		return ringInfo{}, err
	}
	info := ringInfo{aliases: map[string]string{}}
	for _, alias := range found {
		version, spec, err := b.readVersion(ctx, alias)
		if err != nil {
			return ringInfo{}, err
		}
		info.versions = append(info.versions, version)
		info.aliases[version.KID] = alias.name
		info.spec, info.latest = spec, alias.number
	}
	return info, nil
}

func (b *Backend) listVersionAliases(ctx context.Context, ring string) ([]versionAlias, error) {
	prefix := aliasRoot + ring + "/v"
	var found []versionAlias
	var marker *string
	for {
		out, err := b.client.ListAliases(ctx, &kms.ListAliasesInput{Marker: marker})
		if err != nil {
			return nil, mapError("list aliases", err)
		}
		for _, a := range out.Aliases {
			name := aws.ToString(a.AliasName)
			if !strings.HasPrefix(name, prefix) {
				continue
			}
			m := versionAliasExp.FindStringSubmatch(name)
			if m == nil || name != prefix+m[1] {
				continue
			}
			number, _ := strconv.Atoi(m[1])
			found = append(found, versionAlias{number: number, name: name, createdAt: aws.ToTime(a.CreationDate)})
		}
		if !out.Truncated || out.NextMarker == nil {
			break
		}
		marker = out.NextMarker
	}
	sort.Slice(found, func(i, j int) bool { return found[i].number < found[j].number })
	return found, nil
}

func (b *Backend) readVersion(ctx context.Context, alias versionAlias) (keys.SigningKeyVersion, types.KeySpec, error) {
	out, err := b.client.GetPublicKey(ctx, &kms.GetPublicKeyInput{KeyId: aws.String(alias.name)})
	if err != nil {
		return keys.SigningKeyVersion{}, "", mapError("get public key", err)
	}
	if out.KeySpec != types.KeySpecEccNistP256 && out.KeySpec != types.KeySpecEccNistEdwards25519 {
		return keys.SigningKeyVersion{}, "", keys.Rejectf("aws kms key %q is %s, not a signing key", alias.name, out.KeySpec)
	}
	pub, err := x509.ParsePKIXPublicKey(out.PublicKey)
	if err != nil {
		return keys.SigningKeyVersion{}, "", keys.Rejectf("aws kms public key of %q does not parse", alias.name)
	}
	version, err := buildVersion(pub, alias.createdAt)
	return version, out.KeySpec, err
}

func buildVersion(pub crypto.PublicKey, createdAt time.Time) (keys.SigningKeyVersion, error) {
	alg, err := keys.ReadAlgorithm(pub)
	if err != nil {
		return keys.SigningKeyVersion{}, err
	}
	kid, err := keys.BuildKeyID(pub)
	if err != nil {
		return keys.SigningKeyVersion{}, err
	}
	return keys.SigningKeyVersion{KID: kid, Algorithm: alg, PublicKey: pub, CreatedAt: createdAt}, nil
}

func buildKeySpec(alg keys.Algorithm) (types.KeySpec, error) {
	switch alg {
	case keys.ES256:
		return types.KeySpecEccNistP256, nil
	case keys.EdDSA:
		return types.KeySpecEccNistEdwards25519, nil
	default:
		return "", keys.Rejectf("signing algorithm %q is not ES256 or EdDSA", alg)
	}
}

func buildVersionAlias(ring string, version int) string {
	return aliasRoot + ring + "/v" + strconv.Itoa(version)
}

// resolveKeyID maps a bare KEYS_CIPHER_KEY name to alias/kumi/<name>; an alias, a key id or an ARN goes as it is.
func resolveKeyID(keyRef string) string {
	if strings.HasPrefix(keyRef, "alias/") || strings.HasPrefix(keyRef, "arn:") || isKeyID(keyRef) {
		return keyRef
	}
	return aliasRoot + keyRef
}

func isKeyID(s string) bool {
	return keyIDPattern.MatchString(s)
}

func buildEncryptionContext(aad []byte) map[string]string {
	return map[string]string{contextKey: base64.RawURLEncoding.EncodeToString(aad)}
}

var (
	unavailableCodes = map[string]bool{
		"ThrottlingException":         true,
		"KMSInternalException":        true,
		"DependencyTimeoutException":  true,
		"LimitExceededException":      true,
		"KeyUnavailableException":     true,
		"ServiceUnavailableException": true,
	}
	invalidCodes = map[string]bool{
		"InvalidCiphertextException": true,
		"IncorrectKeyException":      true,
	}
)

func mapError(op string, err error) error {
	if api, ok := errors.AsType[smithy.APIError](err); ok {
		switch {
		case invalidCodes[api.ErrorCode()]:
			return fmt.Errorf("keys: aws kms %s: %s: %w", op, api.ErrorCode(), keys.ErrInvalidCiphertext)
		case unavailableCodes[api.ErrorCode()]:
			return keys.Unavailablef("aws kms %s: %s", op, api.ErrorCode())
		}
		if resp, ok := errors.AsType[*smithyhttp.ResponseError](err); ok && resp.HTTPStatusCode() >= 500 {
			return keys.Unavailablef("aws kms %s: %s", op, api.ErrorCode())
		}
		return keys.Rejectf("aws kms %s: %s", op, api.ErrorCode())
	}
	return keys.Unavailablef("aws kms %s: %v", op, err)
}
