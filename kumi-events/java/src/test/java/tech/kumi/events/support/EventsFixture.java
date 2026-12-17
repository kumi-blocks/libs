package tech.kumi.events.support;

import java.time.Clock;
import java.time.Duration;
import java.util.List;
import java.util.function.BooleanSupplier;
import javax.sql.DataSource;
import org.springframework.jdbc.core.JdbcTemplate;
import tech.kumi.core.id.UuidV7Generator;
import tech.kumi.events.repository.OutboxLockRepository;
import tech.kumi.store.entity.OutboxMessage;
import tech.kumi.store.repository.OutboxRepository;
import tech.kumi.store.service.TenantTransactionService;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;

public class EventsFixture {

    protected static final PostgresTestDatabase DATABASE = PostgresTestDatabase.startDatabase();
    protected static final KafkaTestBroker BROKER = KafkaTestBroker.startBroker();
    protected static final String SOURCE = "kumi/core-kura";

    protected final DataSource dataSource = DATABASE.getAppDataSource();
    protected final JdbcTemplate jdbc = new JdbcTemplate(dataSource);
    protected final TenantTransactionService transactions = new TenantTransactionService(dataSource, List.of());
    protected final OutboxRepository outbox = new OutboxRepository(dataSource, new UuidV7Generator(Clock.systemUTC()));
    protected final OutboxLockRepository lockRepository = new OutboxLockRepository(dataSource);

    protected static OutboxMessage buildMessage(String topic, String aggregateId, long version) {
        return OutboxMessage.builder()
                .aggregateType("account")
                .aggregateId(aggregateId)
                .aggregateVersion(version)
                .eventType("kura.account.changed.v1")
                .topic(topic)
                .payload((aggregateId + "@" + version).getBytes())
                .build();
    }

    protected void writeOutbox(Tenant tenant, OutboxMessage... messages) {
        TenantContext.runWithTenant(tenant, () -> transactions.runInTransaction(() -> outbox.writeMessages(messages)));
    }

    protected int countPending(Tenant tenant, String topic) {
        return TenantContext.callWithTenant(
                tenant,
                () -> transactions.callInTransaction(() -> jdbc.queryForObject(
                        "SELECT count(*) FROM outbox WHERE topic = ? AND published_at IS NULL", Integer.class, topic)));
    }

    protected static void waitFor(String what, BooleanSupplier condition) {
        long deadline = System.nanoTime() + Duration.ofSeconds(30).toNanos();
        while (!condition.getAsBoolean()) {
            if (System.nanoTime() > deadline) {
                throw new AssertionError("timed out waiting for " + what);
            }
            try {
                Thread.sleep(50);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new AssertionError(e);
            }
        }
    }
}
