package tech.kumi.store.config;

import javax.sql.DataSource;
import org.springframework.beans.factory.ObjectProvider;
import org.springframework.boot.autoconfigure.AutoConfiguration;
import org.springframework.boot.autoconfigure.condition.ConditionalOnBean;
import org.springframework.boot.autoconfigure.condition.ConditionalOnMissingBean;
import org.springframework.boot.context.properties.EnableConfigurationProperties;
import org.springframework.boot.jdbc.autoconfigure.DataSourceAutoConfiguration;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Import;
import tech.kumi.core.error.ErrorDefinition;
import tech.kumi.core.id.UuidV7Generator;
import tech.kumi.store.repository.IdempotencyRepository;
import tech.kumi.store.repository.OutboxRepository;
import tech.kumi.store.service.IdempotencyService;
import tech.kumi.store.service.TenantTransactionService;
import tech.kumi.tenancy.config.KumiTenancyAutoConfiguration;

@AutoConfiguration(
        after = {DataSourceAutoConfiguration.class, KumiTenancyAutoConfiguration.class},
        afterName = "org.springframework.boot.hibernate.autoconfigure.HibernateJpaAutoConfiguration")
@ConditionalOnBean(DataSource.class)
@EnableConfigurationProperties(KumiStoreProperties.class)
@Import({JpaTenantTransactionConfiguration.class, JdbcTenantTransactionConfiguration.class})
public class KumiStoreAutoConfiguration {

    @Bean
    @ConditionalOnMissingBean
    public OutboxRepository outboxRepository(DataSource dataSource, UuidV7Generator uuidV7Generator) {
        return new OutboxRepository(dataSource, uuidV7Generator);
    }

    @Bean
    @ConditionalOnMissingBean
    public IdempotencyRepository idempotencyRepository(DataSource dataSource) {
        return new IdempotencyRepository(dataSource);
    }

    @Bean
    @ConditionalOnMissingBean
    public IdempotencyService idempotencyService(
            TenantTransactionService tenantTransactionService,
            IdempotencyRepository idempotencyRepository,
            KumiStoreProperties properties,
            ObjectProvider<ErrorDefinition> blockErrors) {
        return new IdempotencyService(
                tenantTransactionService,
                idempotencyRepository,
                properties.getIdempotencyRetention(),
                blockErrors.orderedStream().toList());
    }
}
