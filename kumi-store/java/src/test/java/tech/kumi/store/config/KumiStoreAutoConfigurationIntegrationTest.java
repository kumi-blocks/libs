package tech.kumi.store.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import jakarta.persistence.EntityManager;
import jakarta.persistence.EntityManagerFactory;
import java.util.UUID;
import javax.sql.DataSource;
import org.junit.jupiter.api.Test;
import org.springframework.boot.autoconfigure.AutoConfigurations;
import org.springframework.boot.test.context.FilteredClassLoader;
import org.springframework.boot.test.context.runner.ApplicationContextRunner;
import org.springframework.dao.DataAccessException;
import org.springframework.orm.jpa.JpaTransactionManager;
import org.springframework.orm.jpa.SharedEntityManagerCreator;
import tech.kumi.core.config.KumiCoreAutoConfiguration;
import tech.kumi.store.repository.OutboxRepository;
import tech.kumi.store.service.TenantTransactionService;
import tech.kumi.store.support.PostgresTestDatabase;
import tech.kumi.store.support.StoreFixture;
import tech.kumi.store.support.jpa.AccountEntity;
import tech.kumi.store.support.jpa.JpaTestSupport;
import tech.kumi.tenancy.config.KumiTenancyAutoConfiguration;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;

class KumiStoreAutoConfigurationIntegrationTest extends StoreFixture {

    private final ApplicationContextRunner runner = new ApplicationContextRunner()
            .withConfiguration(AutoConfigurations.of(
                    KumiCoreAutoConfiguration.class,
                    KumiTenancyAutoConfiguration.class,
                    KumiStoreAutoConfiguration.class))
            .withPropertyValues("TENANCY_TENANTS=01900000-0000-7000-8000-000000000001=acme")
            .withBean(DataSource.class, () -> dataSource, definition -> definition.setDestroyMethodName(""));

    @Test
    void withAnEntityManagerFactoryTheTenantTransactionCarriesJpaWrites() {
        runner.withBean(
                        EntityManagerFactory.class,
                        () -> JpaTestSupport.buildEntityManagerFactory(dataSource),
                        definition -> definition.setDestroyMethodName("close"))
                .run(context -> {
                    TenantTransactionService transactions = context.getBean(TenantTransactionService.class);
                    OutboxRepository contextOutbox = context.getBean(OutboxRepository.class);
                    EntityManager entityManager = SharedEntityManagerCreator.createSharedEntityManager(
                            context.getBean(EntityManagerFactory.class));
                    Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
                    UUID accountId = UUID.randomUUID();

                    TenantContext.runWithTenant(
                            tenant,
                            () -> transactions.runInTransaction(() -> {
                                entityManager.persist(new AccountEntity(accountId, tenant.id(), "main"));
                                entityManager.flush();
                                contextOutbox.writeMessages(buildMessage(accountId));
                                assertThatThrownBy(() -> transactions.callInSavepoint(() -> {
                                            insertAccount(tenant.id(), accountId);
                                            return null;
                                        }))
                                        .isInstanceOf(DataAccessException.class);
                            }));

                    assertThat(countRows(tenant, "account")).isEqualTo(1);
                    assertThat(countRows(tenant, "outbox")).isEqualTo(1);
                });
    }

    @Test
    void aJdbcOnlyServiceKeepsTheJdbcTransactionUnchanged() {
        runner.withClassLoader(new FilteredClassLoader(EntityManagerFactory.class, JpaTransactionManager.class))
                .run(context -> {
                    assertThat(context).hasSingleBean(TenantTransactionService.class);
                    TenantTransactionService transactions = context.getBean(TenantTransactionService.class);
                    OutboxRepository contextOutbox = context.getBean(OutboxRepository.class);
                    Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);

                    TenantContext.runWithTenant(
                            tenant,
                            () -> transactions.runInTransaction(() -> {
                                UUID accountId = UUID.randomUUID();
                                insertAccount(tenant.id(), accountId);
                                contextOutbox.writeMessages(buildMessage(accountId));
                            }));
                    TenantContext.runWithTenant(
                            tenant,
                            () -> assertThatThrownBy(() -> transactions.runInTransaction(() -> {
                                        insertAccount(tenant.id(), UUID.randomUUID());
                                        contextOutbox.writeMessages(buildMessage(UUID.randomUUID()));
                                        throw new IllegalStateException("use case failed");
                                    }))
                                    .isInstanceOf(IllegalStateException.class));

                    assertThat(countRows(tenant, "account")).isEqualTo(1);
                    assertThat(countRows(tenant, "outbox")).isEqualTo(1);
                    assertThat(TenantContext.callWithTenant(
                                    tenant,
                                    () -> transactions.callInTransaction(() -> jdbc.queryForObject(
                                            "SELECT current_setting('kumi.tenant_id')", String.class))))
                            .isEqualTo(tenant.id().toString());
                });
    }
}
