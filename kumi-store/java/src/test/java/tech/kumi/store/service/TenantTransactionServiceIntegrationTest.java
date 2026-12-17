package tech.kumi.store.service;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import com.zaxxer.hikari.HikariDataSource;
import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.transaction.annotation.Isolation;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;
import tech.kumi.store.entity.OutboxMessage;
import tech.kumi.store.entity.TransactionOptions;
import tech.kumi.store.exception.OutboxMessageNotFoundException;
import tech.kumi.store.support.PostgresTestDatabase;
import tech.kumi.store.support.StoreFixture;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;

class TenantTransactionServiceIntegrationTest extends StoreFixture {

    private static void raise(JdbcTemplate jdbc, String code) {
        jdbc.execute("DO $$ BEGIN RAISE EXCEPTION 'forced' USING ERRCODE = '" + code + "'; END $$");
    }

    @Test
    void suiteRunsWithARoleSubjectToRls() {
        Map<String, Object> role =
                jdbc.queryForMap("SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = current_user");
        assertThat(role).containsEntry("rolsuper", false).containsEntry("rolbypassrls", false);
    }

    @Test
    void transactionWithoutTenantFailsBeforeReachingTheDatabase() {
        AtomicInteger calls = new AtomicInteger();
        assertThatThrownBy(() -> transactions.runInTransaction(calls::incrementAndGet))
                .isInstanceOfSatisfying(
                        KumiException.class,
                        error -> assertThat(error.hasCode(ErrorCode.TENANT_NOT_RESOLVED))
                                .isTrue());
        assertThat(calls).hasValue(0);
    }

    @Test
    void tenantScopeIsSetAtTheStartOfTheTransaction() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        Map<String, Object> scope = TenantContext.callWithTenant(
                tenant,
                () -> transactions.callInTransaction(() -> jdbc.queryForMap(
                        "SELECT current_schema() AS schema, current_setting('kumi.tenant_id') AS tenant")));
        assertThat(scope)
                .containsEntry("schema", "shared")
                .containsEntry("tenant", tenant.id().toString());
    }

    @Test
    void tenantCannotReadOrWriteAnotherTenantsRows() {
        Tenant owner = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        Tenant intruder = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        OutboxMessage message = buildMessage(UUID.randomUUID());
        UUID accountId = createAccount(owner, message);

        assertThat(countRows(intruder, "account")).isZero();
        assertThat(countRows(intruder, "outbox")).isZero();
        assertThat(fetchPending(intruder, 100)).isEmpty();
        TenantContext.runWithTenant(intruder, () -> {
            for (String statement :
                    List.of("UPDATE account SET name = 'hacked' WHERE id = ?", "DELETE FROM account WHERE id = ?")) {
                assertThat(transactions.callInTransaction(() -> jdbc.update(statement, accountId)))
                        .isZero();
            }
            assertThatThrownBy(() -> transactions.runInTransaction(() -> insertAccount(owner.id(), UUID.randomUUID())))
                    .isInstanceOfSatisfying(
                            DataAccessException.class,
                            error -> assertThat(findSqlState(error)).isEqualTo("42501"));
            assertThatThrownBy(
                            () -> transactions.runInTransaction(() -> jdbc.update("""
                    INSERT INTO outbox (id, tenant_id, aggregate_type, aggregate_id, aggregate_version, event_type, topic, payload)
                    VALUES (?, ?, 'account', 'x', 1, 'e', 't', '')""", UUID.randomUUID(), owner.id())))
                    .isInstanceOfSatisfying(
                            DataAccessException.class,
                            error -> assertThat(findSqlState(error)).isEqualTo("42501"));
            assertThatThrownBy(() -> transactions.runInTransaction(() -> outbox.markPublished(List.of(message.id()))))
                    .isInstanceOf(OutboxMessageNotFoundException.class);
            assertThatThrownBy(() -> transactions.runInTransaction(() -> outbox.markFailed(message.id(), null)))
                    .isInstanceOf(OutboxMessageNotFoundException.class);
        });
        assertThat(countRows(owner, "account")).isEqualTo(1);
        assertThat(fetchPending(owner, 10)).hasSize(1);
    }

    @Test
    void schemaFollowsTheTenantOnAReusedConnection() throws SQLException {
        Tenant one = PostgresTestDatabase.newTenant(PostgresTestDatabase.SCHEMA_ONE);
        Tenant two = PostgresTestDatabase.newTenant(PostgresTestDatabase.SCHEMA_TWO);
        try (HikariDataSource single = DATABASE.createAppDataSource(1)) {
            TenantTransactionService singleTransactions = new TenantTransactionService(single, List.of());
            JdbcTemplate singleJdbc = new JdbcTemplate(single);
            TenantContext.runWithTenant(
                    one,
                    () -> singleTransactions.runInTransaction(() -> singleJdbc.update(
                            "INSERT INTO account (id, tenant_id, name) VALUES (?, ?, 'main')",
                            UUID.randomUUID(),
                            one.id())));
            for (int round = 0; round < 3; round++) {
                for (Object[] expected : new Object[][] {{one, "tenant_one", 1}, {two, "tenant_two", 0}}) {
                    Tenant tenant = (Tenant) expected[0];
                    Map<String, Object> row = TenantContext.callWithTenant(
                            tenant,
                            () -> singleTransactions.callInTransaction(() -> singleJdbc.queryForMap(
                                    "SELECT current_schema() AS schema, current_setting('kumi.tenant_id') AS tenant, "
                                            + "(SELECT count(*)::int FROM account) AS rows")));
                    assertThat(row)
                            .containsEntry("schema", expected[1])
                            .containsEntry("tenant", tenant.id().toString())
                            .containsEntry("rows", expected[2]);
                }
            }
            assertThat(singleJdbc.queryForObject("SELECT current_setting('kumi.tenant_id', true)", String.class))
                    .isNullOrEmpty();
        }
    }

    @Test
    void schemaSuffixesExposeEverySchemaOfTheTenant() {
        for (Map.Entry<String, String> entry : Map.of("suffixed_ledger", "movement", "suffixed_catalog", "product")
                .entrySet()) {
            DATABASE.executeAdmin(
                    "CREATE SCHEMA " + entry.getKey(),
                    "CREATE TABLE " + entry.getKey() + "." + entry.getValue() + " (id int)",
                    "INSERT INTO " + entry.getKey() + "." + entry.getValue() + " VALUES (1)",
                    "GRANT USAGE ON SCHEMA " + entry.getKey() + " TO " + PostgresTestDatabase.APP_ROLE,
                    "GRANT SELECT ON " + entry.getKey() + "." + entry.getValue() + " TO "
                            + PostgresTestDatabase.APP_ROLE);
        }
        Tenant tenant = PostgresTestDatabase.newTenant("suffixed");
        TenantTransactionService suffixed = new TenantTransactionService(dataSource, List.of("ledger", "catalog"));

        Map<String, Object> row = TenantContext.callWithTenant(
                tenant,
                () -> suffixed.callInTransaction(
                        () -> jdbc.queryForMap(
                                "SELECT current_schema()::text AS schema, (SELECT count(*) FROM movement) + (SELECT count(*) FROM product) AS rows")));

        assertThat(row).containsEntry("schema", "suffixed_ledger").containsEntry("rows", 2L);
        TenantContext.runWithTenant(
                tenant,
                () -> assertThatThrownBy(
                                () -> transactions.runInTransaction(() -> jdbc.execute("SELECT 1 FROM movement")))
                        .isInstanceOf(DataAccessException.class));
    }

    @Test
    void serializationFailureAndDeadlockAreRetried() {
        for (String code : List.of("40001", "40P01")) {
            Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
            AtomicInteger attempts = new AtomicInteger();
            TenantContext.runWithTenant(
                    tenant,
                    () -> transactions.runInTransaction(() -> {
                        insertAccount(tenant.id(), UUID.randomUUID());
                        if (attempts.incrementAndGet() < 3) {
                            raise(jdbc, code);
                        }
                    }));
            assertThat(attempts).hasValue(3);
            assertThat(countRows(tenant, "account")).isEqualTo(1);
        }
    }

    @Test
    void retriesStopAtTheLimitWithAConflict() {
        Map<TransactionOptions, Integer> cases = Map.of(
                TransactionOptions.defaults(), TransactionOptions.DEFAULT_MAX_ATTEMPTS,
                TransactionOptions.defaults().withMaxAttempts(0), 1,
                TransactionOptions.defaults().withMaxAttempts(5), 5);
        cases.forEach((options, expected) -> {
            AtomicInteger attempts = new AtomicInteger();
            TenantContext.runWithTenant(
                    PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA),
                    () -> assertThatThrownBy(() -> transactions.runInTransaction(options, () -> {
                                attempts.incrementAndGet();
                                raise(jdbc, "40001");
                            }))
                            .isInstanceOfSatisfying(KumiException.class, error -> {
                                assertThat(error.hasCode(ErrorCode.CONFLICT)).isTrue();
                                assertThat(findSqlState(error)).isEqualTo("40001");
                            }));
            assertThat(attempts).hasValue(expected);
        });
    }

    @Test
    void otherErrorsAreNotRetriedAndRollBack() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        AtomicInteger attempts = new AtomicInteger();
        TenantContext.runWithTenant(
                tenant,
                () -> assertThatThrownBy(() -> transactions.runInTransaction(() -> {
                            attempts.incrementAndGet();
                            insertAccount(tenant.id(), UUID.randomUUID());
                            outbox.writeMessages(buildMessage(UUID.randomUUID()));
                            raise(jdbc, "23505");
                        }))
                        .isInstanceOf(DataAccessException.class));
        assertThat(attempts).hasValue(1);
        assertThat(countRows(tenant, "account")).isZero();
        assertThat(countRows(tenant, "outbox")).isZero();
    }

    @Test
    void serializableConflictIsRetriedUntilBothCommit() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        TransactionOptions serializable = TransactionOptions.defaults().withIsolation(Isolation.SERIALIZABLE);
        AtomicInteger attempts = new AtomicInteger();
        TenantContext.runWithTenant(
                tenant,
                () -> transactions.runInTransaction(serializable, () -> {
                    int attempt = attempts.incrementAndGet();
                    int seen = jdbc.queryForObject("SELECT count(*) FROM account", Integer.class);
                    if (attempt == 1) {
                        transactions.runInTransaction(serializable, () -> {
                            if (jdbc.queryForObject("SELECT count(*) FROM account", Integer.class) == 0) {
                                insertAccount(tenant.id(), UUID.randomUUID());
                            }
                        });
                    }
                    if (seen == 0) {
                        insertAccount(tenant.id(), UUID.randomUUID());
                    }
                }));
        assertThat(attempts).hasValue(2);
        assertThat(countRows(tenant, "account")).isEqualTo(1);
    }

    @Test
    void transactionHonorsIsolationAndAccessMode() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        String query =
                "SELECT current_setting('transaction_isolation') AS isolation, current_setting('transaction_read_only') AS ro";
        TenantContext.runWithTenant(tenant, () -> {
            assertThat(transactions.callInTransaction(() -> jdbc.queryForMap(query)))
                    .containsEntry("isolation", "read committed")
                    .containsEntry("ro", "off");
            assertThat(transactions.callInTransaction(
                            TransactionOptions.defaults()
                                    .withIsolation(Isolation.REPEATABLE_READ)
                                    .withReadOnly(),
                            () -> jdbc.queryForMap(query)))
                    .containsEntry("isolation", "repeatable read")
                    .containsEntry("ro", "on");
        });
    }

    @Test
    void savepointRequiresAnActiveTransaction() {
        assertThatThrownBy(() -> transactions.callInSavepoint(() -> 1)).isInstanceOf(IllegalStateException.class);
    }

    @Test
    void rawQueryOutsideTheTransactionSeesNoRows() throws SQLException {
        createAccount(
                PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA), buildMessage(UUID.randomUUID()));
        try (Connection connection = DriverManager.getConnection(
                        DATABASE.getJdbcUrl(), DATABASE.getAppUser(), DATABASE.getAppPassword());
                ResultSet rows = connection.createStatement().executeQuery("SELECT count(*) FROM shared.account")) {
            rows.next();
            assertThat(rows.getInt(1)).isZero();
        }
    }

    private static String findSqlState(Throwable error) {
        for (Throwable current = error; current != null; current = current.getCause()) {
            if (current instanceof SQLException sql) {
                return sql.getSQLState();
            }
        }
        return null;
    }
}
