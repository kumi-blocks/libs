package tech.kumi.auth.service;

import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.PublicKey;
import java.security.Signature;
import java.security.spec.MGF1ParameterSpec;
import java.security.spec.PSSParameterSpec;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Base64;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Optional;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;
import tech.kumi.auth.entity.AuthClaims;
import tech.kumi.auth.entity.ExternalIssuer;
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
    public static final Set<String> EXTERNAL_ALGORITHMS = Set.of("RS256", "PS256", "ES256", "ES384", "EdDSA");

    private static final Pattern SEGMENT_PATTERN = Pattern.compile("^[A-Za-z0-9_-]+$");
    private static final JsonMapper MAPPER = JsonMapper.builder().build();

    private final IJwksClientPort keys;
    private final String issuer;
    private final String audience;
    private final Duration leeway;
    private final Clock clock;
    private final ExternalIssuer external;

    public TokenVerifier(IJwksClientPort keys, String issuer, String audience, Duration leeway, Clock clock) {
        this(keys, issuer, audience, leeway, clock, null);
    }

    public TokenVerifier(
            IJwksClientPort keys,
            String issuer,
            String audience,
            Duration leeway,
            Clock clock,
            ExternalIssuer external) {
        boolean noAudience = audience == null || audience.isEmpty();
        if (keys == null
                || issuer == null
                || issuer.isEmpty()
                || (noAudience && (external == null || external.scopePrefix().isEmpty()))) {
            throw new IllegalArgumentException("auth: verifier needs keys, issuer and audience");
        }
        if (external != null && external.sharedTenancy() && external.singleTenant() != null) {
            throw new IllegalArgumentException("auth: a single tenant and external shared tenancy exclude each other");
        }
        if (external != null && external.singleTenant() == null && !external.sharedTenancy()) {
            throw new IllegalArgumentException(
                    "auth: AUTH_PROFILE=external needs TENANCY_MODE=single or AUTH_EXTERNAL_SHARED_TENANCY=true");
        }
        this.keys = keys;
        this.issuer = issuer;
        this.audience = noAudience ? "" : audience;
        this.leeway = leeway;
        this.clock = clock;
        this.external = external;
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
        Set<String> algorithms = external == null ? ALLOWED_ALGORITHMS : EXTERNAL_ALGORITHMS;
        if (!algorithms.contains(algorithm) || header.has("crit")) {
            throw rejectToken("malformed token or algorithm not allowed");
        }
        String kid = header.path("kid").asString("");
        PublicKey key = findKey(kid, algorithm);
        if (!verifySignature(algorithm, key, parts)) {
            throw rejectToken("invalid signature");
        }
        AuthClaims claims = checkClaims(readJson(parts[1]));
        if (external == null
                && !KeyIdParser.parseKeyIdTenant(kid)
                        .map(claims.tenantId()::equals)
                        .orElse(false)) {
            throw rejectToken("token kid does not belong to its tid");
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
                || (!audience.isEmpty() && !readAudience(claims).contains(audience))) {
            throw rejectToken("token claims rejected");
        }
        Instant notBefore = readNumericDate(claims, "nbf");
        Instant issuedAt = readNumericDate(claims, "iat");
        if (now.minus(leeway).isAfter(expiresAt)
                || (notBefore != null && now.plus(leeway).isBefore(notBefore))
                || (issuedAt != null && now.plus(leeway).isBefore(issuedAt))) {
            throw rejectToken("token claims rejected");
        }
        return new AuthClaims(
                readTenant(claims),
                claims.path("sub").asString(""),
                readClientId(claims),
                readScopes(claims),
                claims.path("iss").asString(""),
                expiresAt);
    }

    private UUID readTenant(JsonNode claims) {
        String claim = external == null ? ExternalIssuer.DEFAULT_TENANT_CLAIM : external.tenantClaim();
        UUID single = external == null ? null : external.singleTenant();
        JsonNode value = claims.path(claim);
        if (value.isMissingNode()
                || value.isNull()
                || (value.isString() && value.asString().isEmpty())) {
            if (single != null) {
                return single;
            }
            throw rejectToken("token has no " + claim);
        }
        UUID tenantId = (value.isString() ? TenantClaimService.parseTenantId(value.asString()) : Optional.<UUID>empty())
                .orElseThrow(() -> rejectToken("token " + claim + " is not a tenant id"));
        if (single != null && !single.equals(tenantId)) {
            throw rejectToken("token " + claim + " is not the configured tenant");
        }
        return tenantId;
    }

    private List<String> readScopes(JsonNode claims) {
        List<String> names = external == null ? List.of(ExternalIssuer.DEFAULT_SCOPE_CLAIM) : external.scopeClaims();
        String prefix = external == null ? "" : external.scopePrefix();
        Set<String> scopes = new LinkedHashSet<>();
        for (String name : names) {
            for (String value : readScopeClaim(name, claims.path(name))) {
                if (prefix.isEmpty()) {
                    scopes.add(value);
                } else if (value.startsWith(prefix) && value.length() > prefix.length()) {
                    scopes.add(value.substring(prefix.length()));
                }
            }
        }
        return List.copyOf(scopes);
    }

    private List<String> readScopeClaim(String name, JsonNode value) {
        if (value.isMissingNode() || value.isNull()) {
            return List.of();
        }
        if (value.isString()) {
            String scope = value.asString().strip();
            return scope.isEmpty() ? List.of() : List.of(scope.split("\\s+"));
        }
        if (value.isArray() && external != null) {
            List<String> values = new ArrayList<>();
            for (JsonNode item : value) {
                if (!item.isString()) {
                    throw rejectToken("token " + name + " has a value that is not a string");
                }
                values.add(item.asString());
            }
            return values;
        }
        throw rejectToken("token " + name + " is not a scope list");
    }

    private String readClientId(JsonNode claims) {
        List<String> names = external == null ? List.of("client_id") : List.of("client_id", "azp", "appid");
        for (String name : names) {
            JsonNode value = claims.path(name);
            if (value.isMissingNode() || value.isNull()) {
                continue;
            }
            if (!value.isString()) {
                throw rejectToken("token " + name + " is not a string");
            }
            if (!value.asString().isEmpty()) {
                return value.asString();
            }
        }
        return "";
    }

    private static boolean verifySignature(String algorithm, PublicKey key, String[] parts) {
        byte[] input = (parts[0] + "." + parts[1]).getBytes(StandardCharsets.US_ASCII);
        try {
            byte[] signature = Base64.getUrlDecoder().decode(parts[2]);
            Signature verifier = buildSignature(algorithm, signature.length);
            if (verifier == null) {
                return false;
            }
            verifier.initVerify(key);
            verifier.update(input);
            return verifier.verify(signature);
        } catch (GeneralSecurityException | IllegalArgumentException e) {
            return false;
        }
    }

    private static Signature buildSignature(String algorithm, int signatureLength) throws GeneralSecurityException {
        return switch (algorithm) {
            case "EdDSA" -> Signature.getInstance("Ed25519");
            case "ES256" -> signatureLength == 64 ? Signature.getInstance("SHA256withECDSAinP1363Format") : null;
            case "ES384" -> signatureLength == 96 ? Signature.getInstance("SHA384withECDSAinP1363Format") : null;
            case "RS256" -> Signature.getInstance("SHA256withRSA");
            case "PS256" -> {
                Signature pss = Signature.getInstance("RSASSA-PSS");
                pss.setParameter(new PSSParameterSpec("SHA-256", "MGF1", MGF1ParameterSpec.SHA256, 32, 1));
                yield pss;
            }
            default -> null;
        };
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
