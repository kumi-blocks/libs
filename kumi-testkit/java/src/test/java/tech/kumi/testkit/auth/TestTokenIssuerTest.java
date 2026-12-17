package tech.kumi.testkit.auth;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.catchThrowableOfType;

import java.net.http.HttpClient;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.function.Supplier;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.springframework.test.context.DynamicPropertyRegistry;
import tech.kumi.auth.entity.AuthClaims;
import tech.kumi.auth.integration.jwks.JwksClientAdapter;
import tech.kumi.auth.service.TokenVerifier;
import tech.kumi.core.error.KumiException;

class TestTokenIssuerTest {

    private static final String TENANT = "01900000-0000-7000-8000-000000000001";

    private final TestTokenIssuer issuer = new TestTokenIssuer();

    @AfterEach
    void closeIssuer() {
        issuer.close();
    }

    @Test
    void tokensVerifyAgainstTheServedJwks() {
        TokenVerifier verifier = buildVerifier(issuer.startJwksServer());

        AuthClaims claims = verifier.verifyAuthorization(issuer.buildAuthorization(TENANT, "ledger:ledgers:read"));

        assertThat(claims.tenantId()).hasToString(TENANT);
        assertThat(claims.scopes()).containsExactly("ledger:ledgers:read");
        assertThat(claims.subject()).isEqualTo("authtest");
        assertThat(issuer.startJwksServer()).isEqualTo(issuer.startJwksServer());
    }

    @Test
    void aTenantSignedForAfterTheFirstFetchIsServedOnRefetch() {
        TokenVerifier verifier = buildVerifier(issuer.startJwksServer(), Duration.ZERO);
        verifier.verify(issuer.signToken(TENANT));
        String other = "01900000-0000-7000-8000-000000000002";

        AuthClaims claims = verifier.verify(issuer.signToken(other));

        assertThat(claims.tenantId()).hasToString(other);
        assertThat(issuer.buildJwks())
                .contains(TestTokenIssuer.buildTenantKeyId(TENANT), TestTokenIssuer.buildTenantKeyId(other));
    }

    @Test
    void customTokensCanBreakTheRules() {
        TokenVerifier verifier = buildVerifier(issuer.startJwksServer());
        String noTenant =
                issuer.signToken(TestToken.builder().scopes(List.of("a:b")).build());
        String expired = issuer.signToken(TestToken.builder()
                .tenantId(TENANT)
                .expiresAt(Instant.now().minus(Duration.ofHours(1)))
                .build());
        String otherAudience = issuer.signToken(TestToken.builder()
                .tenantId(TENANT)
                .audience("kura")
                .subject("s")
                .clientId("c")
                .issuer(TestTokenIssuer.ISSUER_URL)
                .build());

        for (String token : List.of(noTenant, expired, otherAudience)) {
            KumiException error = catchThrowableOfType(KumiException.class, () -> verifier.verify(token));
            assertThat(error.getCode()).isEqualTo("KUMI-0002");
        }
    }

    @Test
    void registerAuthPropertiesPointsTheStarterAtTheIssuer() {
        Map<String, Supplier<Object>> properties = new HashMap<>();
        DynamicPropertyRegistry registry = properties::put;

        issuer.registerAuthProperties(registry);

        assertThat(properties.get("AUTH_JWKS_URL").get()).isEqualTo(issuer.startJwksServer());
        assertThat(properties.get("AUTH_ISSUER").get()).isEqualTo(TestTokenIssuer.ISSUER_URL);
        assertThat(properties.get("AUTH_AUDIENCE").get()).isEqualTo(TestTokenIssuer.AUDIENCE);
        assertThat(properties.get("AUTH_JWKS_MIN_REFRESH_WAIT").get()).isEqualTo("0s");
    }

    private static TokenVerifier buildVerifier(String url) {
        return buildVerifier(url, Duration.ofSeconds(30));
    }

    private static TokenVerifier buildVerifier(String url, Duration minRefreshWait) {
        JwksClientAdapter keys = new JwksClientAdapter(
                url, HttpClient.newHttpClient(), Clock.systemUTC(), Duration.ofMinutes(10), minRefreshWait);
        return new TokenVerifier(
                keys, TestTokenIssuer.ISSUER_URL, TestTokenIssuer.AUDIENCE, Duration.ofSeconds(30), Clock.systemUTC());
    }
}
