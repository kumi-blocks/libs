package tech.kumi.store.config;

import javax.sql.DataSource;
import org.springframework.boot.autoconfigure.condition.ConditionalOnMissingBean;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import tech.kumi.store.service.TenantTransactionService;

@Configuration(proxyBeanMethods = false)
class JdbcTenantTransactionConfiguration {

    @Bean
    @ConditionalOnMissingBean
    TenantTransactionService tenantTransactionService(DataSource dataSource, KumiStoreProperties properties) {
        return new TenantTransactionService(dataSource, properties.getSchemaSuffixes());
    }
}
