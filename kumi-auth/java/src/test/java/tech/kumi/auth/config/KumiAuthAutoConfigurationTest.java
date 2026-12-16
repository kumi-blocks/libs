package tech.kumi.auth.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.time.Duration;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.springframework.boot.autoconfigure.AutoConfigurations;
import org.springframework.boot.test.context.runner.WebApplicationContextRunner;
import tech.kumi.auth.context.AuthContext;
import tech.kumi.auth.entity.AuthConfig;
import tech.kumi.auth.integration.kafka.AccessRevocationWatcher;
import tech.kumi.auth.integration.kafka.KeyRotationWatcher;
import tech.kumi.auth.service.RevocationRegistry;
import tech.kumi.auth.service.RoutePolicy;
import tech.kumi.auth.service.TokenVerifier;
import tech.kumi.core.config.KumiCoreAutoConfiguration;
import tech.kumi.core.error.KumiException;
import tech.kumi.tenancy.api.interceptor.ITenantClaimSource;
import tech.kumi.tenancy.config.KumiTenancyAutoConfiguration;

class KumiAuthAutoConfigurationTest {

    private final WebApplicationContextRunner runner = new WebApplicationContextRunner()
            .withConfiguration(AutoConfigurations.of(
                    KumiCoreAutoConfiguration.class,
                    KumiTenancyAutoConfiguration.class,
                    KumiAuthAutoConfiguration.class))
            .withPropertyValues("TENANCY_TENANTS=01900000-0000-7000-8000-000000000001=acme");

    @Test
    void wiresTheVerifierFromTheEnvironmentKeys() {
        runner.withPropertyValues(
                        "AUTH_JWKS_URL=http://localhost:1/jwks",
                        "AUTH_ISSUER=http://dev-issuer:8085",
                        "AUTH_AUDIENCE=kura",
                        "AUTH_LEEWAY=1m")
                .run(context -> {
                    assertThat(context).hasSingleBean(TokenVerifier.class);
                    assertThat(context).hasSingleBean(RoutePolicy.class);
                    assertThat(context).hasSingleBean(ITenantClaimSource.class);
                    assertThat(context.getBean(AuthConfig.class).leeway()).isEqualTo(Duration.ofMinutes(1));
                });
    }

    @Test
    void kafkaBrokersEnableTheRotationWatcher() {
        runner.withPropertyValues(
                        "AUTH_JWKS_URL=http://localhost:1/jwks",
                        "AUTH_ISSUER=i",
                        "AUTH_AUDIENCE=a",
                        "KAFKA_BROKERS=127.0.0.1:1")
                .run(context -> {
                    assertThat(context).hasSingleBean(KeyRotationWatcher.class);
                    assertThat(context).hasSingleBean(AccessRevocationWatcher.class);
                });
    }

    @Test
    void revocationBrokersEnableOnlyTheRevocationWatcher() {
        runner.withPropertyValues(
                        "AUTH_JWKS_URL=http://localhost:1/jwks",
                        "AUTH_ISSUER=i",
                        "AUTH_AUDIENCE=a",
                        "AUTH_REVOCATION_BROKERS=127.0.0.1:1",
                        "AUTH_REVOCATION_LOOKBACK=6m")
                .run(context -> {
                    assertThat(context).hasSingleBean(AccessRevocationWatcher.class);
                    assertThat(context).doesNotHaveBean(KeyRotationWatcher.class);
                    assertThat(context.getBean(AuthConfig.class).revocationLookback())
                            .isEqualTo(Duration.ofMinutes(6));
                });
    }

    @Test
    void withoutBrokersTheRegistryStaysEmptyAndNoWatcherRuns() {
        runner.withPropertyValues("AUTH_JWKS_URL=http://localhost:1/jwks", "AUTH_ISSUER=i", "AUTH_AUDIENCE=a")
                .run(context -> {
                    assertThat(context).hasSingleBean(RevocationRegistry.class);
                    assertThat(context).doesNotHaveBean(AccessRevocationWatcher.class);
                });
    }

    @Test
    void failsWithoutTheRequiredKeys() {
        runner.run(context -> assertThat(context).hasFailed());
    }

    @Test
    void configValidationListsEveryProblem() {
        AuthConfig config = AuthConfig.readConfig(Map.of("AUTH_LEEWAY", "10m", "AUTH_REVOCATION_LOOKBACK", "0s")::get);

        assertThatThrownBy(config::validate)
                .hasMessageContaining("AUTH_REVOCATION_LOOKBACK")
                .hasMessageContaining("AUTH_JWKS_URL")
                .hasMessageContaining("AUTH_ISSUER")
                .hasMessageContaining("AUTH_AUDIENCE")
                .hasMessageContaining("AUTH_LEEWAY");
        assertThatThrownBy(() -> AuthConfig.readConfig(Map.of("AUTH_LEEWAY", "soon")::get))
                .hasMessageContaining("AUTH_LEEWAY");
        assertThat(AuthConfig.readConfig(Map.<String, String>of()::get).jwksMinRefreshWait())
                .isEqualTo(Duration.ofSeconds(30));
    }

    @Test
    void authContextOutsideARequestHasNoClaims() {
        assertThat(AuthContext.findClaims()).isEmpty();
        assertThatThrownBy(AuthContext::requireClaims).isInstanceOf(KumiException.class);
    }
}
