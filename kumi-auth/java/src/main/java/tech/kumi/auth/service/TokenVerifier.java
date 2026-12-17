package tech.kumi.auth.service;

import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.PublicKey;
import java.security.Signature;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.Arrays;
import java.util.Base64;
import java.util.List;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;
import tech.kumi.auth.entity.AuthClaims;
import tech.kumi.auth.exception.KeysUnavailableException;
import tech.kumi.auth.exception.UnknownKeyException;
import tech.kumi.auth.integration.jwks.IJwksClientPort;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;
import tech.kumi.tenancy.service.TenantClaimService;
import tools.jackson.databind.JsonNode;
import tools.jackson.databind.json.JsonMapper;

public class TokenVerifier {

    public static final Set<String> ALLOWED_ALGORITHMS = Set.of("EdDSA", "ES256");

    private static final Pattern SEGMENT_PATTERN = Pattern.compile("^[A-Za-z0-9_-]+$");
    private static final JsonMapper MAPPER = JsonMapper.builder().build();

    private final IJwksClientPort keys;
    private final String issuer;
    private final String audience;
    private final Duration leeway;
    private final Clock clock;
    private final RevocationRegistry revocations;

    public TokenVerifier(IJwksClientPort keys, String issuer, String audience, Duration leeway, Clock clock) {
        this(keys, issuer, audience, leeway, clock, null);
    }

    public TokenVerifier(
            IJwksClientPort keys,
            String issuer,
            String audience,
            Duration leeway,
            Clock clock,
            RevocationRegistry revocations) {
        if (keys == null || issuer == null || issuer.isEmpty() || audience == null || audience.isEmpty()) {
            throw new IllegalArgumentException("auth: verifier needs keys, issuer and audience");
        }
        this.keys = keys;
        this.issuer = issuer;
        this.audience = audience;
        this.leeway = leeway;
        this.clock = clock;
        this.revocations = revocations;
    }

    public AuthClaims verifyAuthorization(String header) {
        return verify(readBearer(header));
    }

    public AuthClaims verify(String raw) {
        String[] parts = raw == null ? new String[0] : raw.split("\\.", -1);
        if (parts.length != 3
                || Arrays.stream(parts)
                        .anyMatch(part -> !SEGMENT_PATTERN.matcher(part).matches())) {
            throw rejectToken("malformed token or algorithm not allowed");
        }
        JsonNode header = readJson(parts[0]);
        String algorithm = header.path("alg").asString("");
        if (!ALLOWED_ALGORITHMS.contains(algorithm) || header.has("crit")) {
            throw rejectToken("malformed token or algorithm not allowed");
        }
        String kid = header.path("kid").asString("");
        PublicKey key = findKey(kid, algorithm);
        if (!verifySignature(algorithm, key, parts)) {
            throw rejectToken("invalid signature");
        }
        AuthClaims claims = checkClaims(readJson(parts[1]));
        if (revocations != null && revocations.isRevoked(claims)) {
            throw rejectToken("token revoked");
        }
        return claims;
    }

    private PublicKey findKey(String kid, String algorithm) {
        try {
            return keys.findKey(kid, algorithm);
        } catch (KeysUnavailableException e) {
            throw new KumiException(ErrorCode.UNAVAILABLE, "token signing keys are unavailable", e);
        } catch (UnknownKeyException e) {
            throw rejectToken("unknown signing key");
        }
    }

    private AuthClaims checkClaims(JsonNode claims) {
        if (!claims.isObject()) {
            throw rejectToken("token claims rejected");
        }
        Instant now = clock.instant();
        Instant expiresAt = readNumericDate(claims, "exp");
        if (expiresAt == null) {
            throw rejectToken("token has no exp");
        }
        if (!issuer.equals(claims.path("iss").asString(null))
                || !readAudience(claims).contains(audience)) {
            throw rejectToken("token claims rejected");
        }
        Instant notBefore = readNumericDate(claims, "nbf");
        Instant issuedAt = readNumericDate(claims, "iat");
        if (now.minus(leeway).isAfter(expiresAt)
                || (notBefore != null && now.plus(leeway).isBefore(notBefore))
                || (issuedAt != null && now.plus(leeway).isBefore(issuedAt))) {
            throw rejectToken("token claims rejected");
        }
        String tid = claims.path("tid").isString() ? claims.path("tid").asString() : "";
        if (tid.isEmpty()) {
            throw rejectToken("token has no tid");
        }
        UUID tenantId =
                TenantClaimService.parseTenantId(tid).orElseThrow(() -> rejectToken("token tid is not a tenant id"));
        String scope = claims.path("scope").asString("").strip();
        List<String> scopes = scope.isEmpty() ? List.of() : List.of(scope.split("\\s+"));
        return new AuthClaims(
                tenantId,
                claims.path("sub").asString(""),
                claims.path("client_id").asString(""),
                scopes,
                claims.path("iss").asString(""),
                issuedAt,
                expiresAt);
    }

    private static boolean verifySignature(String algorithm, PublicKey key, String[] parts) {
        byte[] input = (parts[0] + "." + parts[1]).getBytes(StandardCharsets.US_ASCII);
        try {
            byte[] signature = Base64.getUrlDecoder().decode(parts[2]);
            Signature verifier;
            if ("EdDSA".equals(algorithm)) {
                verifier = Signature.getInstance("Ed25519");
            } else {
                if (signature.length != 64) {
                    return false;
                }
                verifier = Signature.getInstance("SHA256withECDSAinP1363Format");
            }
            verifier.initVerify(key);
            verifier.update(input);
            return verifier.verify(signature);
        } catch (GeneralSecurityException | IllegalArgumentException e) {
            return false;
        }
    }

    private static List<String> readAudience(JsonNode claims) {
        JsonNode aud = claims.path("aud");
        if (aud.isString()) {
            return List.of(aud.asString());
        }
        if (aud.isArray()) {
            return aud.valueStream()
                    .filter(JsonNode::isString)
                    .map(JsonNode::asString)
                    .toList();
        }
        return List.of();
    }

    private static Instant readNumericDate(JsonNode claims, String name) {
        JsonNode value = claims.get(name);
        if (value == null || value.isNull()) {
            return null;
        }
        if (!value.isNumber()) {
            throw rejectToken("token claims rejected");
        }
        return Instant.ofEpochSecond(value.asLong());
    }

    private static JsonNode readJson(String segment) {
        try {
            JsonNode node = MAPPER.readTree(Base64.getUrlDecoder().decode(segment));
            if (!node.isObject()) {
                throw rejectToken("malformed token or algorithm not allowed");
            }
            return node;
        } catch (KumiException e) {
            throw e;
        } catch (RuntimeException e) {
            throw rejectToken("malformed token or algorithm not allowed");
        }
    }

    private static String readBearer(String header) {
        if (header == null) {
            throw rejectToken("bearer token is required");
        }
        int separator = header.indexOf(' ');
        String token = separator < 0 ? "" : header.substring(separator + 1).strip();
        if (separator < 0 || !"bearer".equalsIgnoreCase(header.substring(0, separator)) || token.isEmpty()) {
            throw rejectToken("bearer token is required");
        }
        return token;
    }

    private static KumiException rejectToken(String detail) {
        return new KumiException(ErrorCode.UNAUTHENTICATED, detail);
    }
}
