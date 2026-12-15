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
import tech.kumi.auth.integration.kafka.KeyRotationWatcher;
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
                .run(context -> assertThat(context).hasSingleBean(KeyRotationWatcher.class));
    }

    @Test
    void failsWithoutTheRequiredKeys() {
        runner.run(context -> assertThat(context).hasFailed());
    }

    @Test
    void configValidationListsEveryProblem() {
        AuthConfig config = AuthConfig.readConfig(Map.of("AUTH_LEEWAY", "10m")::get);

        assertThatThrownBy(config::validate)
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
    void externalProfileInSingleModeWiresTheVerifier() {
        singleTenantRunner()
                .withPropertyValues(
                        "AUTH_JWKS_URL=http://localhost:1/jwks",
                        "AUTH_ISSUER=https://idp.example/realms/byoc",
                        "AUTH_AUDIENCE=kura",
                        "AUTH_PROFILE=external",
                        "AUTH_TENANT_CLAIM=kumi_tid",
                        "AUTH_SCOPE_CLAIMS=scp, roles")
                .run(context -> {
                    assertThat(context).hasSingleBean(TokenVerifier.class);
                    assertThat(context.getBean(AuthConfig.class).scopeClaims()).containsExactly("scp", "roles");
                });
    }

    @Test
    void externalProfileWithoutATenancyChoiceFails() {
        runner.withPropertyValues(
                        "AUTH_JWKS_URL=http://localhost:1/jwks",
                        "AUTH_ISSUER=https://idp.example",
                        "AUTH_AUDIENCE=kura",
                        "AUTH_PROFILE=external")
                .run(context -> assertThat(context)
                        .hasFailed()
                        .getFailure()
                        .hasStackTraceContaining("AUTH_EXTERNAL_SHARED_TENANCY=true"));
        runner.withPropertyValues(
                        "AUTH_JWKS_URL=http://localhost:1/jwks",
                        "AUTH_ISSUER=https://idp.example",
                        "AUTH_AUDIENCE=kura",
                        "AUTH_PROFILE=external",
                        "AUTH_EXTERNAL_SHARED_TENANCY=true")
                .run(context -> assertThat(context).hasSingleBean(TokenVerifier.class));
    }

    @Test
    void kumiProfileRefusesExternalSettings() {
        AuthConfig config = AuthConfig.readConfig(Map.of(
                "AUTH_JWKS_URL", "u",
                "AUTH_ISSUER", "i",
                "AUTH_AUDIENCE", "a",
                "AUTH_TENANT_CLAIM", "kumi_tid",
                "AUTH_SCOPE_CLAIMS", "roles",
                "AUTH_SCOPE_PREFIX", "kura/",
                "AUTH_EXTERNAL_SHARED_TENANCY", "true")::get);

        assertThatThrownBy(config::validate)
                .hasMessageContaining("AUTH_TENANT_CLAIM is only valid with AUTH_PROFILE=external")
                .hasMessageContaining("AUTH_SCOPE_CLAIMS")
                .hasMessageContaining("AUTH_SCOPE_PREFIX")
                .hasMessageContaining("AUTH_EXTERNAL_SHARED_TENANCY");
        assertThatThrownBy(() -> AuthConfig.readConfig(Map.of("AUTH_PROFILE", "okta")::get)
                        .validate())
                .hasMessageContaining("invalid AUTH_PROFILE");
        assertThatThrownBy(() -> AuthConfig.readConfig(Map.of("AUTH_EXTERNAL_SHARED_TENANCY", "yes")::get))
                .hasMessageContaining("not a boolean");
    }

    @Test
    void externalProfileNeedsAudienceOrScopePrefix() {
        Map<String, String> cognito = Map.of(
                "AUTH_JWKS_URL", "u", "AUTH_ISSUER", "i", "AUTH_PROFILE", "external", "AUTH_SCOPE_PREFIX", "kura/");
        AuthConfig.readConfig(cognito::get).validate();
        assertThatThrownBy(() -> AuthConfig.readConfig(
                                Map.of("AUTH_JWKS_URL", "u", "AUTH_ISSUER", "i", "AUTH_PROFILE", "external")::get)
                        .validate())
                .hasMessageContaining("unless AUTH_SCOPE_PREFIX");
    }

    private static WebApplicationContextRunner singleTenantRunner() {
        return new WebApplicationContextRunner()
                .withConfiguration(AutoConfigurations.of(
                        KumiCoreAutoConfiguration.class,
                        KumiTenancyAutoConfiguration.class,
                        KumiAuthAutoConfiguration.class))
                .withPropertyValues(
                        "TENANCY_MODE=single",
                        "TENANCY_TENANT_ID=01900000-0000-7000-8000-000000000001",
                        "TENANCY_SCHEMA=acme");
    }

    @Test
    void authContextOutsideARequestHasNoClaims() {
        assertThat(AuthContext.findClaims()).isEmpty();
        assertThatThrownBy(AuthContext::requireClaims).isInstanceOf(KumiException.class);
    }
}
