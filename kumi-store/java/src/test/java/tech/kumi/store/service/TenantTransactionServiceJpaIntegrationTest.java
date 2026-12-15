package tech.kumi.store.service;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import jakarta.persistence.EntityManager;
import jakarta.persistence.EntityManagerFactory;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.Test;
import org.springframework.dao.DataAccessException;
import org.springframework.orm.jpa.SharedEntityManagerCreator;
import org.springframework.transaction.annotation.Isolation;
import tech.kumi.store.entity.OutboxMessage;
import tech.kumi.store.entity.TransactionOptions;
import tech.kumi.store.support.PostgresTestDatabase;
import tech.kumi.store.support.StoreFixture;
import tech.kumi.store.support.jpa.AccountEntity;
import tech.kumi.store.support.jpa.JpaTestSupport;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;

class TenantTransactionServiceJpaIntegrationTest extends StoreFixture {

    private static final EntityManagerFactory FACTORY =
            JpaTestSupport.buildEntityManagerFactory(DATABASE.getAppDataSource());

    private final EntityManager entityManager = SharedEntityManagerCreator.createSharedEntityManager(FACTORY);
    private final TenantTransactionService jpaTransactions =
            JpaTestSupport.buildTenantTransactionService(FACTORY, dataSource);

    @AfterAll
    static void closeFactory() {
        FACTORY.close();
    }

    @Test
    void theEntityManagerUsesTheTenantScopedConnectionOfTheTransaction() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        List<Object> seen = TenantContext.callWithTenant(
                tenant,
                () -> jpaTransactions.callInTransaction(() -> {
                    Object[] row = (Object[]) entityManager
                            .createNativeQuery(
                                    "SELECT pg_backend_pid(), current_setting('kumi.tenant_id'), current_schema()::text")
                            .getSingleResult();
                    int jdbcPid = jdbc.queryForObject("SELECT pg_backend_pid()", Integer.class);
                    return List.of(row[0], row[1], row[2], jdbcPid);
                }));
        assertThat(seen.get(0)).isEqualTo(seen.get(3));
        assertThat(seen.get(1)).isEqualTo(tenant.id().toString());
        assertThat(seen.get(2)).isEqualTo(PostgresTestDatabase.SHARED_SCHEMA);
    }

    @Test
    void aJpaWriteAndAnOutboxWriteCommitTogether() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        UUID accountId = UUID.randomUUID();
        TenantContext.runWithTenant(
                tenant,
                () -> jpaTransactions.runInTransaction(() -> {
                    entityManager.persist(new AccountEntity(accountId, tenant.id(), "main"));
                    outbox.writeMessages(buildMessage(accountId));
                }));

        assertThat(countRows(tenant, "account")).isEqualTo(1);
        assertThat(countRows(tenant, "outbox")).isEqualTo(1);
        AccountEntity found = TenantContext.callWithTenant(
                tenant,
                () -> jpaTransactions.callInTransaction(() -> entityManager.find(AccountEntity.class, accountId)));
        assertThat(found.getName()).isEqualTo("main");
    }

    @Test
    void aJpaWriteAndAnOutboxWriteRollBackTogetherWhenTheUseCaseFails() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        TenantContext.runWithTenant(
                tenant,
                () -> assertThatThrownBy(() -> jpaTransactions.runInTransaction(() -> {
                            UUID accountId = UUID.randomUUID();
                            entityManager.persist(new AccountEntity(accountId, tenant.id(), "main"));
                            entityManager.flush();
                            outbox.writeMessages(buildMessage(accountId));
                            throw new IllegalStateException("use case failed");
                        }))
                        .isInstanceOf(IllegalStateException.class));

        assertThat(countRows(tenant, "account")).isZero();
        assertThat(countRows(tenant, "outbox")).isZero();
    }

    @Test
    void aJpaWriteForAnotherTenantIsRejectedByRlsInsideTheTenantTransaction() {
        Tenant owner = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        Tenant intruder = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        UUID ownerAccount = UUID.randomUUID();
        TenantContext.runWithTenant(
                owner,
                () -> jpaTransactions.runInTransaction(
                        () -> entityManager.persist(new AccountEntity(ownerAccount, owner.id(), "main"))));

        TenantContext.runWithTenant(intruder, () -> {
            assertThatThrownBy(() -> jpaTransactions.runInTransaction(() -> {
                        entityManager.persist(new AccountEntity(UUID.randomUUID(), owner.id(), "forged"));
                        outbox.writeMessages(buildMessage(UUID.randomUUID()));
                    }))
                    .satisfies(error -> assertThat(findSqlState(error)).isEqualTo("42501"));
            assertThat(jpaTransactions.callInTransaction(() -> entityManager.find(AccountEntity.class, ownerAccount)))
                    .isNull();
            assertThat(jpaTransactions.callInTransaction(() -> entityManager
                            .createQuery("UPDATE AccountEntity a SET a.name = 'hacked' WHERE a.id = :id")
                            .setParameter("id", ownerAccount)
                            .executeUpdate()))
                    .isZero();
        });

        assertThat(countRows(intruder, "outbox")).isZero();
        assertThat(countRows(owner, "account")).isEqualTo(1);
        AccountEntity kept = TenantContext.callWithTenant(
                owner,
                () -> jpaTransactions.callInTransaction(() -> entityManager.find(AccountEntity.class, ownerAccount)));
        assertThat(kept.getName()).isEqualTo("main");
    }

    @Test
    void eachRetryStartsWithAFreshEntityManager() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        AtomicInteger attempts = new AtomicInteger();
        List<AccountEntity> persisted = new ArrayList<>();
        TenantContext.runWithTenant(
                tenant,
                () -> jpaTransactions.runInTransaction(() -> {
                    assertThat(persisted).noneMatch(entityManager::contains);
                    assertThat(entityManager
                                    .createQuery("SELECT a FROM AccountEntity a", AccountEntity.class)
                                    .getResultList())
                            .isEmpty();
                    AccountEntity account = new AccountEntity(UUID.randomUUID(), tenant.id(), "main");
                    persisted.add(account);
                    entityManager.persist(account);
                    entityManager.flush();
                    if (attempts.incrementAndGet() < 3) {
                        jdbc.execute("DO $$ BEGIN RAISE EXCEPTION 'forced' USING ERRCODE = '40001'; END $$");
                    }
                }));

        assertThat(attempts).hasValue(3);
        assertThat(countRows(tenant, "account")).isEqualTo(1);
    }

    @Test
    void isolationAndReadOnlyHoldWithJpa() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        String query =
                "SELECT current_setting('transaction_isolation') AS isolation, current_setting('transaction_read_only') AS ro";
        TenantContext.runWithTenant(tenant, () -> {
            assertThat(jpaTransactions.callInTransaction(() -> jdbc.queryForMap(query)))
                    .containsEntry("isolation", "read committed")
                    .containsEntry("ro", "off");
            assertThat(jpaTransactions.callInTransaction(
                            TransactionOptions.defaults()
                                    .withIsolation(Isolation.REPEATABLE_READ)
                                    .withReadOnly(),
                            () -> jdbc.queryForMap(query)))
                    .containsEntry("isolation", "repeatable read")
                    .containsEntry("ro", "on");
            assertThatThrownBy(() -> jpaTransactions.runInTransaction(
                            TransactionOptions.defaults().withReadOnly(),
                            () -> insertAccount(tenant.id(), UUID.randomUUID())))
                    .isInstanceOf(DataAccessException.class);
        });
    }

    @Test
    void aFailedSavepointKeepsTheOuterJpaWork() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        UUID accountId = UUID.randomUUID();
        TenantContext.runWithTenant(
                tenant,
                () -> jpaTransactions.runInTransaction(() -> {
                    entityManager.persist(new AccountEntity(accountId, tenant.id(), "main"));
                    entityManager.flush();
                    assertThatThrownBy(() -> jpaTransactions.callInSavepoint(() -> {
                                insertAccount(tenant.id(), accountId);
                                return null;
                            }))
                            .isInstanceOf(DataAccessException.class);
                }));

        assertThat(countRows(tenant, "account")).isEqualTo(1);
    }

    @Test
    void jdbcAndJpaServicesSeeTheSameRows() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        OutboxMessage message = buildMessage(UUID.randomUUID());
        UUID accountId = createAccount(tenant, message);

        Map<String, Object> row = TenantContext.callWithTenant(
                tenant,
                () -> jpaTransactions.callInTransaction(() -> Map.of(
                        "name",
                                entityManager
                                        .find(AccountEntity.class, accountId)
                                        .getName(),
                        "pending", outbox.fetchPending(10).size())));

        assertThat(row).containsEntry("name", "main").containsEntry("pending", 1);
    }

    private static String findSqlState(Throwable error) {
        for (Throwable current = error; current != null; current = current.getCause()) {
            if (current instanceof SQLException sql && sql.getSQLState() != null) {
                return sql.getSQLState();
            }
        }
        return null;
    }
}
