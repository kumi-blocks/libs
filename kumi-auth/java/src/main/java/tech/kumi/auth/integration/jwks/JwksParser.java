package tech.kumi.auth.integration.jwks;

import java.math.BigInteger;
import java.security.AlgorithmParameters;
import java.security.GeneralSecurityException;
import java.security.KeyFactory;
import java.security.PublicKey;
import java.security.spec.ECGenParameterSpec;
import java.security.spec.ECParameterSpec;
import java.security.spec.ECPoint;
import java.security.spec.ECPublicKeySpec;
import java.security.spec.RSAPublicKeySpec;
import java.security.spec.X509EncodedKeySpec;
import java.util.ArrayList;
import java.util.Base64;
import java.util.HexFormat;
import java.util.List;
import tech.kumi.auth.entity.SigningKey;
import tools.jackson.databind.JsonNode;
import tools.jackson.databind.json.JsonMapper;

public abstract class JwksParser {

    private static final JsonMapper MAPPER = JsonMapper.builder().build();
    private static final byte[] ED25519_PREFIX = HexFormat.of().parseHex("302a300506032b6570032100");

    private JwksParser() {}

    public static List<SigningKey> parseKeys(String json) {
        JsonNode keys = MAPPER.readTree(json).path("keys");
        if (!keys.isArray()) {
            throw new IllegalArgumentException("jwks has no keys array");
        }
        List<SigningKey> parsed = new ArrayList<>();
        for (JsonNode key : keys) {
            SigningKey signingKey = parseKey(key);
            if (signingKey != null) {
                parsed.add(signingKey);
            }
        }
        return parsed;
    }

    private static SigningKey parseKey(JsonNode key) {
        String kty = key.path("kty").asString("");
        String curve = key.path("crv").asString("");
        try {
            PublicKey publicKey;
            if ("OKP".equals(kty) && "Ed25519".equals(curve)) {
                publicKey = buildEd25519(decode(key.path("x").asString("")));
            } else if ("EC".equals(kty) && "P-256".equals(curve)) {
                publicKey = buildEcKey(
                        "secp256r1",
                        32,
                        decode(key.path("x").asString("")),
                        decode(key.path("y").asString("")));
            } else if ("EC".equals(kty) && "P-384".equals(curve)) {
                publicKey = buildEcKey(
                        "secp384r1",
                        48,
                        decode(key.path("x").asString("")),
                        decode(key.path("y").asString("")));
            } else if ("RSA".equals(kty)) {
                publicKey = buildRsa(
                        decode(key.path("n").asString("")), decode(key.path("e").asString("")));
            } else {
                return null;
            }
            return new SigningKey(
                    key.path("kid").asString(""),
                    key.path("use").asString(""),
                    key.path("alg").asString(""),
                    curve,
                    publicKey);
        } catch (GeneralSecurityException | IllegalArgumentException e) {
            return null;
        }
    }

    private static PublicKey buildEd25519(byte[] x) throws GeneralSecurityException {
        if (x.length != 32) {
            throw new IllegalArgumentException("ed25519 key must have 32 bytes");
        }
        byte[] encoded = new byte[ED25519_PREFIX.length + x.length];
        System.arraycopy(ED25519_PREFIX, 0, encoded, 0, ED25519_PREFIX.length);
        System.arraycopy(x, 0, encoded, ED25519_PREFIX.length, x.length);
        return KeyFactory.getInstance("Ed25519").generatePublic(new X509EncodedKeySpec(encoded));
    }

    private static PublicKey buildEcKey(String curveName, int size, byte[] x, byte[] y)
            throws GeneralSecurityException {
        if (x.length != size || y.length != size) {
            throw new IllegalArgumentException(curveName + " coordinates must have " + size + " bytes");
        }
        AlgorithmParameters parameters = AlgorithmParameters.getInstance("EC");
        parameters.init(new ECGenParameterSpec(curveName));
        ECParameterSpec spec = parameters.getParameterSpec(ECParameterSpec.class);
        ECPoint point = new ECPoint(new BigInteger(1, x), new BigInteger(1, y));
        return KeyFactory.getInstance("EC").generatePublic(new ECPublicKeySpec(point, spec));
    }

    private static PublicKey buildRsa(byte[] modulus, byte[] exponent) throws GeneralSecurityException {
        if (modulus.length == 0 || exponent.length == 0) {
            throw new IllegalArgumentException("rsa key needs n and e");
        }
        return KeyFactory.getInstance("RSA")
                .generatePublic(new RSAPublicKeySpec(new BigInteger(1, modulus), new BigInteger(1, exponent)));
    }

    private static byte[] decode(String value) {
        return Base64.getUrlDecoder().decode(value);
    }
}
