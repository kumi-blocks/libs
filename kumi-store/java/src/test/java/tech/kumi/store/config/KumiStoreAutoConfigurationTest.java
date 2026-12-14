package tech.kumi.store.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.mockito.Mockito.mock;

import java.time.Duration;
import javax.sql.DataSource;
import org.junit.jupiter.api.Test;
import org.springframework.boot.autoconfigure.AutoConfigurations;
import org.springframework.boot.test.context.runner.ApplicationContextRunner;
import tech.kumi.core.config.KumiCoreAutoConfiguration;
import tech.kumi.store.repository.IdempotencyRepository;
import tech.kumi.store.repository.OutboxRepository;
import tech.kumi.store.service.IdempotencyService;
import tech.kumi.store.service.TenantTransactionService;
import tech.kumi.tenancy.config.KumiTenancyAutoConfiguration;

class KumiStoreAutoConfigurationTest {

    private final ApplicationContextRunner runner = new ApplicationContextRunner()
            .withConfiguration(AutoConfigurations.of(
                    KumiCoreAutoConfiguration.class,
                    KumiTenancyAutoConfiguration.class,
                    KumiStoreAutoConfiguration.class))
            .withPropertyValues("TENANCY_TENANTS=01900000-0000-7000-8000-000000000001=acme");

    @Test
    void registersTheStoreBeansWhenADataSourceExists() {
        runner.withBean(DataSource.class, () -> mock(DataSource.class))
                .withPropertyValues("kumi.store.schema-suffixes=ledger,catalog", "kumi.store.idempotency-retention=1d")
                .run(context -> {
                    assertThat(context)
                            .hasSingleBean(TenantTransactionService.class)
                            .hasSingleBean(OutboxRepository.class)
                            .hasSingleBean(IdempotencyRepository.class)
                            .hasSingleBean(IdempotencyService.class);
                    KumiStoreProperties properties = context.getBean(KumiStoreProperties.class);
                    assertThat(properties.getSchemaSuffixes()).containsExactly("ledger", "catalog");
                    assertThat(properties.getIdempotencyRetention()).isEqualTo(Duration.ofDays(1));
                });
    }

    @Test
    void backsOffWithoutADataSource() {
        runner.run(context -> assertThat(context).doesNotHaveBean(TenantTransactionService.class));
    }
}
