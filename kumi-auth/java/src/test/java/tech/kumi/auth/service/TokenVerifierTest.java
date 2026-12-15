package tech.kumi.auth.service;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.catchThrowableOfType;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import tech.kumi.auth.entity.ExternalIssuer;
import tech.kumi.auth.exception.KeysUnavailableException;
import tech.kumi.auth.integration.jwks.IJwksClientPort;
import tech.kumi.auth.integration.jwks.StaticJwksClientAdapter;
import tech.kumi.auth.support.TestIssuer;
import tech.kumi.core.error.KumiException;

class TokenVerifierTest {

    private static final Instant NOW = Instant.parse("2026-12-14T12:00:00Z");
    private final TestIssuer issuer = new TestIssuer(TestIssuer.TENANT_KEY_ID);
    private final TokenVerifier verifier = new TokenVerifier(
            new StaticJwksClientAdapter(issuer.buildJwks()),
            TestIssuer.ISSUER,
            TestIssuer.AUDIENCE,
            Duration.ofSeconds(30),
            Clock.fixed(NOW, ZoneOffset.UTC));

    @Test
    void verifyAuthorizationReadsTheBearerScheme() {
        String token = issuer.signToken(NOW, "ledger:ledgers:read", "ledger:ledgers:write");

        assertThat(verifier.verifyAuthorization("bearer " + token).scopes())
                .containsExactly("ledger:ledgers:read", "ledger:ledgers:write");
        for (String header : new String[] {null, "", "Bearer", "Bearer   ", "Basic " + token, token}) {
            assertThat(codeOf(() -> verifier.verifyAuthorization(header)))
                    .as(String.valueOf(header))
                    .isEqualTo("KUMI-0002");
        }
    }

    @Test
    void claimsMustBeWellFormed() {
        Map<String, Object> base = buildClaims();
        assertThat(verifier.verify(issuer.signClaims(base)).scopes()).isEmpty();

        assertThat(codeOf(() -> verifier.verify(issuer.signClaims(with(base, "exp", "soon")))))
                .isEqualTo("KUMI-0002");
        assertThat(codeOf(() -> verifier.verify(
                        issuer.signClaims(with(base, "iat", NOW.plusSeconds(120).getEpochSecond())))))
                .isEqualTo("KUMI-0002");
        assertThat(codeOf(() -> verifier.verify(issuer.signClaims(with(base, "tid", 42)))))
                .isEqualTo("KUMI-0002");
        assertThat(codeOf(() -> verifier.verify(issuer.signClaims(with(base, "aud", TestIssuer.AUDIENCE)))))
                .isNull();
        assertThat(codeOf(() -> verifier.verify(issuer.signClaims(with(base, "aud", 7)))))
                .isEqualTo("KUMI-0002");
    }

    @Test
    void headerAndPayloadMustBeJsonObjects() {
        String token = issuer.signToken(NOW);
        String[] parts = token.split("\\.");

        assertThat(codeOf(() -> verifier.verify("WzFd." + parts[1] + "." + parts[2])))
                .isEqualTo("KUMI-0002");
        assertThat(codeOf(() -> verifier.verify(parts[0] + ".WzFd." + parts[2])))
                .isEqualTo("KUMI-0002");
        assertThat(codeOf(() -> verifier.verify(parts[0] + "." + parts[1] + ".A")))
                .isEqualTo("KUMI-0002");
        assertThat(codeOf(() -> verifier.verify(null))).isEqualTo("KUMI-0002");
    }

    @Test
    void unavailableKeysBecomeServiceUnavailable() {
        IJwksClientPort down = new IJwksClientPort() {
            @Override
            public java.security.PublicKey findKey(String kid, String algorithm) {
                throw new KeysUnavailableException("down", null);
            }

            @Override
            public void invalidate() {}
        };
        TokenVerifier unavailable = new TokenVerifier(
                down, TestIssuer.ISSUER, TestIssuer.AUDIENCE, Duration.ZERO, Clock.fixed(NOW, ZoneOffset.UTC));

        assertThat(codeOf(() -> unavailable.verify(issuer.signToken(NOW)))).isEqualTo("KUMI-0015");
    }

    @Test
    void constructorNeedsKeysIssuerAndAudience() {
        Clock clock = Clock.systemUTC();
        assertThatThrownBy(() -> new TokenVerifier(null, "i", "a", Duration.ZERO, clock))
                .isInstanceOf(IllegalArgumentException.class);
        IJwksClientPort keys = new StaticJwksClientAdapter(issuer.buildJwks());
        assertThatThrownBy(() -> new TokenVerifier(keys, "", "a", Duration.ZERO, clock))
                .isInstanceOf(IllegalArgumentException.class);
        assertThatThrownBy(() -> new TokenVerifier(keys, "i", null, Duration.ZERO, clock))
                .isInstanceOf(IllegalArgumentException.class);
    }

    @Test
    void constructorChecksTheExternalTenancyChoice() {
        Clock clock = Clock.systemUTC();
        IJwksClientPort keys = new StaticJwksClientAdapter(issuer.buildJwks());
        UUID tenant = UUID.fromString(TestIssuer.TENANT);
        assertThatThrownBy(() -> new TokenVerifier(
                        keys, "i", "a", Duration.ZERO, clock, new ExternalIssuer("", null, "", null, false)))
                .hasMessageContaining("TENANCY_MODE=single");
        assertThatThrownBy(() -> new TokenVerifier(
                        keys, "i", "a", Duration.ZERO, clock, new ExternalIssuer("", null, "", tenant, true)))
                .hasMessageContaining("exclude");
        assertThatThrownBy(() -> new TokenVerifier(
                        keys, "i", "", Duration.ZERO, clock, new ExternalIssuer("", null, "", tenant, false)))
                .hasMessageContaining("audience");
        assertThat(new TokenVerifier(
                        keys, "i", "", Duration.ZERO, clock, new ExternalIssuer("", null, "kura/", tenant, false)))
                .isNotNull();
    }

    @Test
    void kumiProfileKeepsRejectingExternalTokens() {
        TestIssuer opaque = new TestIssuer("opaque-kid");
        TokenVerifier strict = new TokenVerifier(
                new StaticJwksClientAdapter(opaque.buildJwks()),
                TestIssuer.ISSUER,
                TestIssuer.AUDIENCE,
                Duration.ZERO,
                Clock.fixed(NOW, ZoneOffset.UTC));
        TokenVerifier external = new TokenVerifier(
                new StaticJwksClientAdapter(opaque.buildJwks()),
                TestIssuer.ISSUER,
                TestIssuer.AUDIENCE,
                Duration.ZERO,
                Clock.fixed(NOW, ZoneOffset.UTC),
                new ExternalIssuer("", null, "", UUID.fromString(TestIssuer.TENANT), false));
        String token = opaque.signToken(NOW, "ledger:accounts:read");

        assertThat(codeOf(() -> strict.verify(token))).isEqualTo("KUMI-0002");
        assertThat(external.verify(token).scopes()).containsExactly("ledger:accounts:read");
    }

    private static Map<String, Object> buildClaims() {
        Map<String, Object> claims = new LinkedHashMap<>();
        claims.put("iss", TestIssuer.ISSUER);
        claims.put("aud", new String[] {TestIssuer.AUDIENCE});
        claims.put("tid", TestIssuer.TENANT);
        claims.put("exp", NOW.plusSeconds(60).getEpochSecond());
        return claims;
    }

    private static Map<String, Object> with(Map<String, Object> base, String key, Object value) {
        Map<String, Object> copy = new LinkedHashMap<>(base);
        copy.put(key, value);
        return copy;
    }

    private static String codeOf(org.assertj.core.api.ThrowableAssert.ThrowingCallable call) {
        KumiException error = catchThrowableOfType(KumiException.class, call);
        return error == null ? null : error.getCode();
    }
}
