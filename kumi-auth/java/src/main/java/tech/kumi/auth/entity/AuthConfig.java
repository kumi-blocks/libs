package tech.kumi.auth.entity;

import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Optional;
import java.util.UUID;
import java.util.function.Function;
import org.springframework.boot.convert.DurationStyle;
import tech.kumi.auth.exception.AuthConfigException;

public record AuthConfig(
        String jwksUrl,
        String issuer,
        String audience,
        Duration leeway,
        Duration jwksRefreshEvery,
        Duration jwksMinRefreshWait,
        String profile,
        String tenantClaim,
        List<String> scopeClaims,
        String scopePrefix,
        boolean externalSharedTenancy) {

    public static final String JWKS_URL_KEY = "AUTH_JWKS_URL";
    public static final String ISSUER_KEY = "AUTH_ISSUER";
    public static final String AUDIENCE_KEY = "AUTH_AUDIENCE";
    public static final String LEEWAY_KEY = "AUTH_LEEWAY";
    public static final String JWKS_REFRESH_EVERY_KEY = "AUTH_JWKS_REFRESH_EVERY";
    public static final String JWKS_MIN_REFRESH_WAIT_KEY = "AUTH_JWKS_MIN_REFRESH_WAIT";
    public static final String PROFILE_KEY = "AUTH_PROFILE";
    public static final String TENANT_CLAIM_KEY = "AUTH_TENANT_CLAIM";
    public static final String SCOPE_CLAIMS_KEY = "AUTH_SCOPE_CLAIMS";
    public static final String SCOPE_PREFIX_KEY = "AUTH_SCOPE_PREFIX";
    public static final String EXTERNAL_SHARED_TENANCY_KEY = "AUTH_EXTERNAL_SHARED_TENANCY";

    private static final Duration MAX_LEEWAY = Duration.ofMinutes(5);

    public AuthConfig {
        scopeClaims = List.copyOf(scopeClaims);
    }

    public static AuthConfig readConfig(Function<String, String> lookup) {
        return new AuthConfig(
                readText(lookup, JWKS_URL_KEY),
                readText(lookup, ISSUER_KEY),
                readText(lookup, AUDIENCE_KEY),
                readDuration(lookup, LEEWAY_KEY, Duration.ofSeconds(30)),
                readDuration(lookup, JWKS_REFRESH_EVERY_KEY, Duration.ofMinutes(10)),
                readDuration(lookup, JWKS_MIN_REFRESH_WAIT_KEY, Duration.ofSeconds(30)),
                readText(lookup, PROFILE_KEY),
                readText(lookup, TENANT_CLAIM_KEY),
                readList(lookup, SCOPE_CLAIMS_KEY),
                readText(lookup, SCOPE_PREFIX_KEY),
                readBoolean(lookup, EXTERNAL_SHARED_TENANCY_KEY));
    }

    public AuthProfileEnum parseProfile() {
        return AuthProfileEnum.parseProfile(profile);
    }

    public void validate() {
        List<String> problems = new ArrayList<>();
        if (jwksUrl.isEmpty()) {
            problems.add(JWKS_URL_KEY + " is required");
        }
        if (issuer.isEmpty()) {
            problems.add(ISSUER_KEY + " is required");
        }
        if (leeway.isNegative() || leeway.compareTo(MAX_LEEWAY) > 0) {
            problems.add(LEEWAY_KEY + " must be between 0 and 5m");
        }
        AuthProfileEnum parsed = null;
        try {
            parsed = parseProfile();
        } catch (AuthConfigException e) {
            problems.add(e.getMessage());
        }
        if (parsed == AuthProfileEnum.EXTERNAL) {
            if (audience.isEmpty() && scopePrefix.isEmpty()) {
                problems.add(
                        AUDIENCE_KEY + " is required unless " + SCOPE_PREFIX_KEY + " names the API, as with Cognito");
            }
        } else {
            if (audience.isEmpty()) {
                problems.add(AUDIENCE_KEY + " is required");
            }
            addExternalOnly(problems, TENANT_CLAIM_KEY, !tenantClaim.isEmpty());
            addExternalOnly(problems, SCOPE_CLAIMS_KEY, !scopeClaims.isEmpty());
            addExternalOnly(problems, SCOPE_PREFIX_KEY, !scopePrefix.isEmpty());
            addExternalOnly(problems, EXTERNAL_SHARED_TENANCY_KEY, externalSharedTenancy);
        }
        if (!problems.isEmpty()) {
            throw new AuthConfigException(String.join("; ", problems));
        }
    }

    public Optional<ExternalIssuer> buildExternalIssuer(UUID singleTenant) {
        if (parseProfile() != AuthProfileEnum.EXTERNAL) {
            return Optional.empty();
        }
        return Optional.of(new ExternalIssuer(
                tenantClaim,
                scopeClaims,
                scopePrefix,
                externalSharedTenancy ? null : singleTenant,
                externalSharedTenancy));
    }

    private static void addExternalOnly(List<String> problems, String key, boolean set) {
        if (set) {
            problems.add(key + " is only valid with " + PROFILE_KEY + "=external");
        }
    }

    private static String readText(Function<String, String> lookup, String key) {
        String value = lookup.apply(key);
        return value == null ? "" : value.strip();
    }

    private static List<String> readList(Function<String, String> lookup, String key) {
        String value = readText(lookup, key);
        return value.isEmpty()
                ? List.of()
                : Arrays.stream(value.split(","))
                        .map(String::strip)
                        .filter(item -> !item.isEmpty())
                        .toList();
    }

    private static boolean readBoolean(Function<String, String> lookup, String key) {
        String value = readText(lookup, key);
        if (value.isEmpty() || "false".equalsIgnoreCase(value)) {
            return false;
        }
        if ("true".equalsIgnoreCase(value)) {
            return true;
        }
        throw new AuthConfigException(key + " is not a boolean: " + value);
    }

    private static Duration readDuration(Function<String, String> lookup, String key, Duration fallback) {
        String value = readText(lookup, key);
        if (value.isEmpty()) {
            return fallback;
        }
        try {
            return DurationStyle.detectAndParse(value);
        } catch (IllegalArgumentException e) {
            throw new AuthConfigException(key + " is not a duration: " + value);
        }
    }
}
