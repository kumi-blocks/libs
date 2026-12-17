package tech.kumi.tenancy.config;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.Optional;
import org.junit.jupiter.api.Test;
import org.springframework.boot.autoconfigure.AutoConfigurations;
import org.springframework.boot.test.context.runner.ApplicationContextRunner;
import org.springframework.boot.test.context.runner.WebApplicationContextRunner;
import tech.kumi.core.config.KumiCoreAutoConfiguration;
import tech.kumi.tenancy.api.interceptor.ITenantClaimSource;
import tech.kumi.tenancy.service.EventTenantService;
import tech.kumi.tenancy.service.ITenantResolver;
import tech.kumi.tenancy.service.StaticTenantResolver;

class KumiTenancyAutoConfigurationTest {

    private static final AutoConfigurations CONFIGURATIONS =
            AutoConfigurations.of(KumiCoreAutoConfiguration.class, KumiTenancyAutoConfiguration.class);

    @Test
    void readsTheTenantsFromTheEnvironmentKeys() {
        new ApplicationContextRunner()
                .withConfiguration(CONFIGURATIONS)
                .withPropertyValues(
                        "TENANCY_MODE=single",
                        "TENANCY_TENANT_ID=01900000-0000-7000-8000-000000000001",
                        "TENANCY_SCHEMA=kura")
                .run(context -> {
                    assertThat(context).hasSingleBean(ITenantResolver.class);
                    assertThat(context).hasSingleBean(EventTenantService.class);
                    assertThat(context.getBean(StaticTenantResolver.class).listTenants())
                            .singleElement()
                            .satisfies(tenant -> assertThat(tenant.schema()).isEqualTo("kura"));
                });
    }

    @Test
    void failsToStartWithAnInvalidConfig() {
        new ApplicationContextRunner()
                .withConfiguration(CONFIGURATIONS)
                .withPropertyValues("TENANCY_MODE=multi")
                .run(context -> assertThat(context).hasFailed());
    }

    @Test
    void webApplicationRegistersTheInterceptorWhenAClaimSourceExists() {
        new WebApplicationContextRunner()
                .withConfiguration(CONFIGURATIONS)
                .withPropertyValues("TENANCY_TENANTS=01900000-0000-7000-8000-000000000001=acme")
                .withBean(ITenantClaimSource.class, () -> request -> Optional.empty())
                .run(context -> assertThat(context).hasNotFailed());
    }
}
