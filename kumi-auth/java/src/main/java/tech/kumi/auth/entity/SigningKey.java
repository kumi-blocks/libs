package tech.kumi.auth.entity;

import java.security.PublicKey;

public record SigningKey(String kid, String use, String algorithm, String curve, PublicKey publicKey) {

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
            default -> false;
        };
    }
}
