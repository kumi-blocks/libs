package tech.kumi.auth.entity;

import java.security.PublicKey;
import java.security.interfaces.RSAPublicKey;

public record SigningKey(String kid, String use, String algorithm, String curve, PublicKey publicKey) {

    public static final int MIN_RSA_KEY_BITS = 2048;

    public boolean matches(String keyId, String alg) {
        if (!kid.equals(keyId)) {
            return false;
        }
        if (!use.isEmpty() && !"sig".equals(use)) {
            return false;
        }
        if (!algorithm.isEmpty() && !algorithm.equals(alg)) {
            return false;
        }
        return switch (curve) {
            case "Ed25519" -> "EdDSA".equals(alg);
            case "P-256" -> "ES256".equals(alg);
            case "P-384" -> "ES384".equals(alg);
            default ->
                publicKey instanceof RSAPublicKey rsa
                        && ("RS256".equals(alg) || "PS256".equals(alg))
                        && rsa.getModulus().bitLength() >= MIN_RSA_KEY_BITS;
        };
    }
}
