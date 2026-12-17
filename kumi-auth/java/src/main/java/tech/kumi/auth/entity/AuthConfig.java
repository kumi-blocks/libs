package tech.kumi.auth.entity;

import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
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
        Duration revocationLookback) {

    public static final String JWKS_URL_KEY = "AUTH_JWKS_URL";
    public static final String ISSUER_KEY = "AUTH_ISSUER";
    public static final String AUDIENCE_KEY = "AUTH_AUDIENCE";
    public static final String LEEWAY_KEY = "AUTH_LEEWAY";
    public static final String JWKS_REFRESH_EVERY_KEY = "AUTH_JWKS_REFRESH_EVERY";
    public static final String JWKS_MIN_REFRESH_WAIT_KEY = "AUTH_JWKS_MIN_REFRESH_WAIT";
    public static final String REVOCATION_LOOKBACK_KEY = "AUTH_REVOCATION_LOOKBACK";

    private static final Duration MAX_LEEWAY = Duration.ofMinutes(5);

    public static AuthConfig readConfig(Function<String, String> lookup) {
        return new AuthConfig(
                readText(lookup, JWKS_URL_KEY),
                readText(lookup, ISSUER_KEY),
                readText(lookup, AUDIENCE_KEY),
                readDuration(lookup, LEEWAY_KEY, Duration.ofSeconds(30)),
                readDuration(lookup, JWKS_REFRESH_EVERY_KEY, Duration.ofMinutes(10)),
                readDuration(lookup, JWKS_MIN_REFRESH_WAIT_KEY, Duration.ofSeconds(30)),
                readDuration(lookup, REVOCATION_LOOKBACK_KEY, Duration.ofMinutes(20)));
    }

    public void validate() {
        List<String> problems = new ArrayList<>();
        if (jwksUrl.isEmpty()) {
            problems.add(JWKS_URL_KEY + " is required");
        }
        if (issuer.isEmpty()) {
            problems.add(ISSUER_KEY + " is required");
        }
        if (audience.isEmpty()) {
            problems.add(AUDIENCE_KEY + " is required");
        }
        if (leeway.isNegative() || leeway.compareTo(MAX_LEEWAY) > 0) {
            problems.add(LEEWAY_KEY + " must be between 0 and 5m");
        }
        if (!revocationLookback.isPositive()) {
            problems.add(REVOCATION_LOOKBACK_KEY + " must be positive");
        }
        if (!problems.isEmpty()) {
            throw new AuthConfigException(String.join("; ", problems));
        }
    }

    private static String readText(Function<String, String> lookup, String key) {
        String value = lookup.apply(key);
        return value == null ? "" : value.strip();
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
