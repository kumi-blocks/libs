package keys

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/asn1"
	"math/big"
)

const es256FieldSize = 32

func BuildKeyID(pub crypto.PublicKey) (string, error) {
	var canonical string
	switch k := pub.(type) {
	case *ecdsa.PublicKey:
		if k.Curve != elliptic.P256() {
			return "", Rejectf("only P-256 EC keys are supported")
		}
		point, err := k.ECDH()
		if err != nil {
			return "", Rejectf("read EC point: %v", err)
		}
		raw := point.Bytes()
		x, y := raw[1:1+es256FieldSize], raw[1+es256FieldSize:]
		canonical = `{"crv":"P-256","kty":"EC","x":"` + b64.EncodeToString(x) + `","y":"` + b64.EncodeToString(y) + `"}`
	case ed25519.PublicKey:
		canonical = `{"crv":"Ed25519","kty":"OKP","x":"` + b64.EncodeToString(k) + `"}`
	default:
		return "", Rejectf("unsupported public key type %T", pub)
	}
	sum := sha256.Sum256([]byte(canonical))
	return b64.EncodeToString(sum[:]), nil
}

func ReadAlgorithm(pub crypto.PublicKey) (Algorithm, error) {
	switch k := pub.(type) {
	case *ecdsa.PublicKey:
		if k.Curve == elliptic.P256() {
			return ES256, nil
		}
	case ed25519.PublicKey:
		return EdDSA, nil
	}
	return "", Rejectf("unsupported public key type %T", pub)
}

func EncodeES256Signature(r, s *big.Int) ([]byte, error) {
	if r.Sign() <= 0 || s.Sign() <= 0 || r.BitLen() > 8*es256FieldSize || s.BitLen() > 8*es256FieldSize {
		return nil, Rejectf("ES256 signature values out of range")
	}
	out := make([]byte, 2*es256FieldSize)
	r.FillBytes(out[:es256FieldSize])
	s.FillBytes(out[es256FieldSize:])
	return out, nil
}

func ConvertES256SignatureFromDER(der []byte) ([]byte, error) {
	var sig struct{ R, S *big.Int }
	rest, err := asn1.Unmarshal(der, &sig)
	if err != nil || len(rest) != 0 {
		return nil, Rejectf("ES256 signature is not valid DER")
	}
	return EncodeES256Signature(sig.R, sig.S)
}
