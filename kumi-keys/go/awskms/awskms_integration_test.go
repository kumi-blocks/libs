//go:build integration

package awskms

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/kms/types"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
)

func openEmulator(t *testing.T) (*kms.Client, keys.Backend) {
	t.Helper()
	endpoint := os.Getenv("KEYS_TEST_AWS_ENDPOINT")
	if endpoint == "" {
		t.Skip("KEYS_TEST_AWS_ENDPOINT is not set; run make test-integration")
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "local-kms")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "local-kms")
	cfg := keys.AWSConfig{Region: "eu-west-2", Endpoint: endpoint}
	client, err := NewClient(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	backend, err := (Factory{}).Open(context.Background(), keys.Config{Provider: ProviderName, AWS: cfg})
	if err != nil {
		t.Fatal(err)
	}
	return client, backend
}

func createCipherKey(t *testing.T, client *kms.Client, name string) {
	t.Helper()
	ctx := context.Background()
	created, err := client.CreateKey(ctx, &kms.CreateKeyInput{KeySpec: types.KeySpecSymmetricDefault, KeyUsage: types.KeyUsageTypeEncryptDecrypt})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.CreateAlias(ctx, &kms.CreateAliasInput{AliasName: aws.String(aliasRoot + name), TargetKeyId: created.KeyMetadata.KeyId}); err != nil {
		t.Fatal(err)
	}
}

func TestEmulatorSealsAndOpensWithTheContextBound(t *testing.T) {
	client, backend := openEmulator(t)
	createCipherKey(t, client, "it-secrets")
	k, err := keys.New(backend, keys.Config{CipherKey: "it-secrets"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c := keys.CipherContext{Purpose: "webhook-secret", TenantID: "tenant-a"}
	sealed, err := k.Cipher().Encrypt(ctx, c, []byte("whsec_emulator"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sealed, "kk1.aws.") || k.Cipher().NeedsRewrap(sealed) {
		t.Fatalf("ciphertext %q", sealed)
	}
	plain, err := k.Cipher().Decrypt(ctx, c, sealed)
	if err != nil || string(plain) != "whsec_emulator" {
		t.Fatalf("Decrypt = %q, %v", plain, err)
	}
	if _, err = backend.UnwrapDataKey(ctx, "it-secrets", []byte("not a blob"), []byte("aad")); !errors.Is(err, keys.ErrInvalidCiphertext) && !errors.Is(err, keys.ErrRejected) {
		t.Fatalf("UnwrapDataKey of garbage = %v", err)
	}
	if _, err = k.Cipher().Decrypt(ctx, keys.CipherContext{Purpose: "webhook-secret", TenantID: "tenant-b"}, sealed); err == nil {
		t.Fatal("another tenant opened the secret")
	}
}

func TestEmulatorRotatesAnES256RingAndSignsWithEveryVersion(t *testing.T) {
	_, backend := openEmulator(t)
	ctx := context.Background()
	if err := backend.EnsureRing(ctx, "it-token-signing", keys.ES256); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Rotate(ctx, "it-token-signing"); err != nil {
		t.Fatal(err)
	}
	versions, err := backend.ListVersions(ctx, "it-token-signing")
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 || versions[0].KID == versions[1].KID {
		t.Fatalf("versions = %+v", versions)
	}
	input := []byte("eyJhbGciOiJFUzI1NiJ9.eyJzdWIiOiJ4In0")
	for _, v := range versions {
		sig, signErr := backend.Sign(ctx, "it-token-signing", v.KID, input)
		if signErr != nil {
			t.Fatal(signErr)
		}
		verifySignature(t, v, input, sig)
	}
}
