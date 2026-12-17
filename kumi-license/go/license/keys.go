package license

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
)

//go:embed trusted_keys.json
var embeddedKeys []byte

type TrustedKeys map[string]*ecdsa.PublicKey

type trustedKey struct {
	KID   string `json:"kid"`
	Type  string `json:"kty"`
	Curve string `json:"crv"`
	X     string `json:"x"`
	Y     string `json:"y"`
}

func LoadEmbeddedKeys() (TrustedKeys, error) {
	return ParseTrustedKeys(embeddedKeys)
}

// LoadTrustedKeys is what a product trusts: the keys embedded in the binary and, only in a binary built with the
// kumi_dev tag, the keys of LICENSE_DEV_TRUSTED_KEYS_FILE. A release image is built without the tag.
func LoadTrustedKeys() (TrustedKeys, error) {
	trusted, err := LoadEmbeddedKeys()
	if err != nil {
		return nil, err
	}
	dev, err := readDevKeys()
	if err != nil {
		return nil, err
	}
	for kid, key := range dev {
		if _, ok := trusted[kid]; !ok {
			trusted[kid] = key
		}
	}
	return trusted, nil
}

func ParseTrustedKeys(raw []byte) (TrustedKeys, error) {
	var doc struct {
		Keys []trustedKey `json:"keys"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("license: trusted keys: %w", err)
	}
	out := make(TrustedKeys, len(doc.Keys))
	for _, k := range doc.Keys {
		pub, err := k.toPublicKey()
		if err != nil {
			return nil, fmt.Errorf("license: trusted key %q: %w", k.KID, err)
		}
		if _, ok := out[k.KID]; ok {
			return nil, fmt.Errorf("license: trusted key %q listed twice", k.KID)
		}
		out[k.KID] = pub
	}
	return out, nil
}

func BuildTrustedKey(pub *ecdsa.PublicKey) ([]byte, error) {
	kid, err := keys.BuildKeyID(pub)
	if err != nil {
		return nil, err
	}
	point, err := pub.ECDH()
	if err != nil {
		return nil, err
	}
	raw := point.Bytes()
	return json.Marshal(trustedKey{KID: kid, Type: "EC", Curve: "P-256", X: b64.EncodeToString(raw[1:33]), Y: b64.EncodeToString(raw[33:])})
}

func (k trustedKey) toPublicKey() (*ecdsa.PublicKey, error) {
	if k.KID == "" || k.Type != "EC" || k.Curve != "P-256" {
		return nil, errors.New("want kid, kty EC and crv P-256")
	}
	x, errX := b64.DecodeString(k.X)
	y, errY := b64.DecodeString(k.Y)
	if errX != nil || errY != nil || len(x) != 32 || len(y) != 32 {
		return nil, errors.New("malformed coordinates")
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
	if err != nil {
		return nil, err
	}
	kid, err := keys.BuildKeyID(pub)
	if err != nil {
		return nil, err
	}
	if kid != k.KID {
		return nil, errors.New("kid is not the thumbprint of the key")
	}
	return pub, nil
}
