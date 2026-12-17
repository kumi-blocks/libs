package tech.kumi.testkit.auth;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.catchThrowableOfType;
import static org.awaitility.Awaitility.await;

import java.net.http.HttpClient;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Properties;
import java.util.function.Supplier;
import org.apache.kafka.clients.admin.Admin;
import org.apache.kafka.clients.admin.AdminClientConfig;
import org.apache.kafka.clients.admin.NewTopic;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.springframework.test.context.DynamicPropertyRegistry;
import tech.kumi.auth.entity.AuthClaims;
import tech.kumi.auth.integration.jwks.JwksClientAdapter;
import tech.kumi.auth.integration.kafka.AccessRevocationWatcher;
import tech.kumi.auth.service.RevocationRegistry;
import tech.kumi.auth.service.TokenVerifier;
import tech.kumi.core.error.KumiException;
import tech.kumi.testkit.container.RedpandaTestContainer;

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
    void everyTenantIsSignedWithTheSameOpaqueKid() {
        TokenVerifier verifier = buildVerifier(issuer.startJwksServer(), Duration.ZERO);
        String other = "01900000-0000-7000-8000-000000000002";

        assertThat(verifier.verify(issuer.signToken(TENANT)).tenantId()).hasToString(TENANT);
        assertThat(verifier.verify(issuer.signToken(other)).tenantId()).hasToString(other);
        assertThat(issuer.getKeyId()).startsWith("authtest-").isNotEqualTo(new TestTokenIssuer().getKeyId());
        assertThat(issuer.buildJwks()).contains("\"kid\":\"" + issuer.getKeyId() + "\"");
        assertThat(new TestTokenIssuer("fixed", Clock.systemUTC()).getKeyId()).isEqualTo("fixed");
    }

    @Test
    void aPublishedRevocationRejectsTheTokensIssuedBeforeIt() throws Exception {
        String brokers = RedpandaTestContainer.readBootstrapServers();
        createTopic(brokers);
        RevocationRegistry revocations = new RevocationRegistry(Duration.ofMinutes(20), Clock.systemUTC());
        TokenVerifier verifier = buildVerifier(issuer.startJwksServer(), Duration.ofSeconds(30), revocations);
        String token = issuer.signToken(TestToken.builder()
                .tenantId(TENANT)
                .subject("user-revoked")
                .issuedAt(Instant.now().minusSeconds(60))
                .build());
        assertThat(verifier.verify(token).subject()).isEqualTo("user-revoked");
        AccessRevocationWatcher watcher = new AccessRevocationWatcher(
                brokers, TestAccessRevocation.TOPIC, revocations, Duration.ofMinutes(20), Clock.systemUTC());

        TestAccessRevocation.publishRevocation(brokers, TENANT, "user-revoked", null, Instant.now());
        watcher.start();
        try {
            await().atMost(Duration.ofSeconds(30))
                    .untilAsserted(
                            () -> assertThat(catchThrowableOfType(KumiException.class, () -> verifier.verify(token)))
                                    .isNotNull());
        } finally {
            watcher.stop();
        }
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
        return buildVerifier(url, minRefreshWait, null);
    }

    private static TokenVerifier buildVerifier(String url, Duration minRefreshWait, RevocationRegistry revocations) {
        JwksClientAdapter keys = new JwksClientAdapter(
                url, HttpClient.newHttpClient(), Clock.systemUTC(), Duration.ofMinutes(10), minRefreshWait);
        return new TokenVerifier(
                keys,
                TestTokenIssuer.ISSUER_URL,
                TestTokenIssuer.AUDIENCE,
                Duration.ofSeconds(30),
                Clock.systemUTC(),
                revocations);
    }

    private static void createTopic(String brokers) throws Exception {
        Properties config = new Properties();
        config.put(AdminClientConfig.BOOTSTRAP_SERVERS_CONFIG, brokers);
        try (Admin admin = Admin.create(config)) {
            if (!admin.listTopics().names().get().contains(TestAccessRevocation.TOPIC)) {
                admin.createTopics(List.of(new NewTopic(TestAccessRevocation.TOPIC, 1, (short) 1)))
                        .all()
                        .get();
            }
        }
    }
}
