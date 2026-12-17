package tech.kumi.store.support.jpa;

import jakarta.persistence.EntityManagerFactory;
import java.util.List;
import javax.sql.DataSource;
import org.springframework.orm.jpa.JpaTransactionManager;
import org.springframework.orm.jpa.LocalContainerEntityManagerFactoryBean;
import org.springframework.orm.jpa.vendor.HibernateJpaVendorAdapter;
import tech.kumi.store.service.TenantTransactionService;

public final class JpaTestSupport {

    private JpaTestSupport() {}

    public static EntityManagerFactory buildEntityManagerFactory(DataSource dataSource) {
        LocalContainerEntityManagerFactoryBean factory = new LocalContainerEntityManagerFactoryBean();
        factory.setDataSource(dataSource);
        factory.setJpaVendorAdapter(new HibernateJpaVendorAdapter());
        factory.setPackagesToScan(AccountEntity.class.getPackageName());
        factory.setPersistenceUnitName("kumi-store-test");
        factory.afterPropertiesSet();
        return factory.getObject();
    }

    public static TenantTransactionService buildTenantTransactionService(
            EntityManagerFactory entityManagerFactory, DataSource dataSource) {
        JpaTransactionManager transactionManager = new JpaTransactionManager(entityManagerFactory);
        transactionManager.setDataSource(dataSource);
        return new TenantTransactionService(transactionManager, dataSource, List.of());
    }
}
