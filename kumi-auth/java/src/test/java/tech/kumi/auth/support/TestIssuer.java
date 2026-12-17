package tech.kumi.auth.support;

import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.KeyPair;
import java.security.KeyPairGenerator;
import java.security.Signature;
import java.time.Instant;
import java.util.Arrays;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import tools.jackson.databind.json.JsonMapper;

public final class TestIssuer {

    public static final String ISSUER = "https://issuer.test";
    public static final String AUDIENCE = "kura";
    public static final String TENANT = "01900000-0000-7000-8000-000000000001";
    public static final String TENANT_KEY_ID = TENANT + "-v1";

    private static final JsonMapper MAPPER = JsonMapper.builder().build();

    private final KeyPair keys;
    private final String kid;

    public TestIssuer(String kid) {
        try {
            this.keys = KeyPairGenerator.getInstance("Ed25519").generateKeyPair();
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(e);
        }
        this.kid = kid;
    }

    public String buildJwks() {
        byte[] encoded = keys.getPublic().getEncoded();
        String x = encodeSegment(Arrays.copyOfRange(encoded, encoded.length - 32, encoded.length));
        return "{\"keys\":[{\"kty\":\"OKP\",\"crv\":\"Ed25519\",\"use\":\"sig\",\"alg\":\"EdDSA\",\"kid\":\"" + kid
                + "\",\"x\":\"" + x + "\"}]}";
    }

    public String signToken(Instant now, String... scopes) {
        Map<String, Object> claims = new LinkedHashMap<>();
        claims.put("iss", ISSUER);
        claims.put("aud", List.of(AUDIENCE));
        claims.put("tid", TENANT);
        claims.put("sub", "user-1");
        claims.put("scope", String.join(" ", scopes));
        claims.put("iat", now.getEpochSecond());
        claims.put("exp", now.plusSeconds(3600).getEpochSecond());
        return signClaims(claims);
    }

    public String signClaims(Map<String, Object> claims) {
        String header = encodeSegment(MAPPER.writeValueAsBytes(Map.of("alg", "EdDSA", "kid", kid, "typ", "JWT")));
        String payload = encodeSegment(MAPPER.writeValueAsBytes(claims));
        try {
            Signature signer = Signature.getInstance("Ed25519");
            signer.initSign(keys.getPrivate());
            signer.update((header + "." + payload).getBytes(StandardCharsets.US_ASCII));
            return header + "." + payload + "." + encodeSegment(signer.sign());
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(e);
        }
    }

    private static String encodeSegment(byte[] value) {
        return Base64.getUrlEncoder().withoutPadding().encodeToString(value);
    }
}
