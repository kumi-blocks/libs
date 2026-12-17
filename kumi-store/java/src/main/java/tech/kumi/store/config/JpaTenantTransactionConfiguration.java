package tech.kumi.store.config;

import jakarta.persistence.EntityManagerFactory;
import javax.sql.DataSource;
import org.springframework.boot.autoconfigure.condition.ConditionalOnBean;
import org.springframework.boot.autoconfigure.condition.ConditionalOnClass;
import org.springframework.boot.autoconfigure.condition.ConditionalOnMissingBean;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.orm.jpa.JpaTransactionManager;
import tech.kumi.store.service.TenantTransactionService;

@Configuration(proxyBeanMethods = false)
@ConditionalOnClass({EntityManagerFactory.class, JpaTransactionManager.class})
@ConditionalOnBean(EntityManagerFactory.class)
class JpaTenantTransactionConfiguration {

    @Bean
    @ConditionalOnMissingBean
    TenantTransactionService tenantTransactionService(
            EntityManagerFactory entityManagerFactory, DataSource dataSource, KumiStoreProperties properties) {
        JpaTransactionManager transactionManager = new JpaTransactionManager(entityManagerFactory);
        transactionManager.setDataSource(dataSource);
        return new TenantTransactionService(transactionManager, dataSource, properties.getSchemaSuffixes());
    }
}
