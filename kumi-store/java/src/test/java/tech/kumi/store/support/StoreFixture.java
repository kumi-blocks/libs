package tech.kumi.store.support;

import java.time.Clock;
import java.util.List;
import java.util.UUID;
import javax.sql.DataSource;
import org.springframework.jdbc.core.JdbcTemplate;
import tech.kumi.core.id.UuidV7Generator;
import tech.kumi.store.entity.OutboxMessage;
import tech.kumi.store.repository.OutboxRepository;
import tech.kumi.store.service.TenantTransactionService;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;

public class StoreFixture {

    protected static final PostgresTestDatabase DATABASE = PostgresTestDatabase.startDatabase();
    protected static final UuidV7Generator IDS = new UuidV7Generator(Clock.systemUTC());

    protected final DataSource dataSource = DATABASE.getAppDataSource();
    protected final JdbcTemplate jdbc = new JdbcTemplate(dataSource);
    protected final TenantTransactionService transactions = new TenantTransactionService(dataSource, List.of());
    protected final OutboxRepository outbox = new OutboxRepository(dataSource, IDS);

    protected static OutboxMessage buildMessage(UUID aggregateId) {
        return OutboxMessage.builder()
                .id(IDS.generate())
                .aggregateType("account")
                .aggregateId(aggregateId.toString())
                .aggregateVersion(1)
                .eventType("account.created")
                .topic("kumi.account")
                .headers(java.util.Map.of("traceparent", "00-abc-def-01"))
                .payload("{\"name\":\"main\"}".getBytes())
                .build();
    }

    protected void insertAccount(UUID tenantId, UUID accountId) {
        jdbc.update("INSERT INTO account (id, tenant_id, name) VALUES (?, ?, 'main')", accountId, tenantId);
    }

    protected UUID createAccount(Tenant tenant, OutboxMessage message) {
        UUID accountId = UUID.fromString(message.aggregateId());
        TenantContext.runWithTenant(
                tenant,
                () -> transactions.runInTransaction(() -> {
                    insertAccount(tenant.id(), accountId);
                    outbox.writeMessages(message);
                }));
        return accountId;
    }

    protected int countRows(Tenant tenant, String table) {
        return TenantContext.callWithTenant(
                tenant,
                () -> transactions.callInTransaction(
                        () -> jdbc.queryForObject("SELECT count(*) FROM " + table, Integer.class)));
    }

    protected List<OutboxMessage> fetchPending(Tenant tenant, int limit) {
        return TenantContext.callWithTenant(
                tenant, () -> transactions.callInTransaction(() -> outbox.fetchPending(limit)));
    }
}
