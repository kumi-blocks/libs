package tech.kumi.store.repository;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.time.Instant;
import java.time.temporal.ChronoUnit;
import java.util.ArrayList;
import java.util.List;
import java.util.UUID;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;
import org.springframework.dao.DataAccessException;
import tech.kumi.store.entity.OutboxMessage;
import tech.kumi.store.support.PostgresTestDatabase;
import tech.kumi.store.support.StoreFixture;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;

class OutboxRepositoryIntegrationTest extends StoreFixture {

    @Test
    void entityAndEventAreCommittedTogether() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        OutboxMessage written = buildMessage(UUID.randomUUID());
        createAccount(tenant, written);

        assertThat(countRows(tenant, "account")).isEqualTo(1);
        List<OutboxMessage> pending = fetchPending(tenant, 10);
        assertThat(pending).singleElement().satisfies(message -> {
            assertThat(message.createdAt()).isNotNull();
            assertThat(message)
                    .usingRecursiveComparison()
                    .ignoringFields("createdAt")
                    .isEqualTo(written.toBuilder()
                            .tenantId(tenant.id())
                            .lastError("")
                            .build());
        });
    }

    @Test
    void writeGeneratesMissingIdsAndKeepsTheGivenCreationTime() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SCHEMA_ONE);
        Instant createdAt = Instant.parse("2026-12-13T10:30:00.123456Z");
        OutboxMessage message = buildMessage(UUID.randomUUID()).toBuilder()
                .id(null)
                .headers(null)
                .createdAt(createdAt)
                .build();

        TenantContext.runWithTenant(tenant, () -> transactions.runInTransaction(() -> outbox.writeMessages(message)));

        assertThat(fetchPending(tenant, 10)).singleElement().satisfies(stored -> {
            assertThat(stored.id().version()).isEqualTo(7);
            assertThat(stored.headers()).isEmpty();
            assertThat(stored.createdAt()).isEqualTo(createdAt);
        });
    }

    @Test
    void duplicateOrIncompleteEventRollsBackTheEntity() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        OutboxMessage message = buildMessage(UUID.randomUUID());
        TenantContext.runWithTenant(tenant, () -> {
            assertThatThrownBy(() -> transactions.runInTransaction(() -> {
                        insertAccount(tenant.id(), UUID.randomUUID());
                        outbox.writeMessages(message, message);
                    }))
                    .isInstanceOf(DataAccessException.class);
            assertThatThrownBy(() -> transactions.runInTransaction(() -> {
                        insertAccount(tenant.id(), UUID.randomUUID());
                        outbox.writeMessages(message.toBuilder().payload(null).build());
                    }))
                    .isInstanceOf(DataAccessException.class);
        });
        assertThat(countRows(tenant, "account")).isZero();
        assertThat(countRows(tenant, "outbox")).isZero();
    }

    @Test
    void pendingMessagesComeOldestFirstAndCanBeMarked() {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        Instant base = Instant.now().truncatedTo(ChronoUnit.MICROS);
        List<OutboxMessage> messages = new ArrayList<>();
        for (int i = 0; i < 4; i++) {
            messages.add(buildMessage(UUID.randomUUID()).toBuilder()
                    .createdAt(base.minusSeconds(i))
                    .build());
        }
        TenantContext.runWithTenant(tenant, () -> transactions.runInTransaction(() -> outbox.writeMessages(messages)));

        List<OutboxMessage> pending = fetchPending(tenant, 10);
        assertThat(pending)
                .extracting(OutboxMessage::id)
                .containsExactly(
                        messages.get(3).id(),
                        messages.get(2).id(),
                        messages.get(1).id(),
                        messages.get(0).id());

        TenantContext.runWithTenant(
                tenant,
                () -> transactions.runInTransaction(() -> {
                    outbox.markPublished(
                            List.of(pending.get(0).id(), pending.get(1).id()));
                    outbox.markFailed(pending.get(2).id(), new IllegalStateException("broker down"));
                    outbox.markFailed(pending.get(2).id(), new IllegalStateException("broker still down"));
                }));

        List<OutboxMessage> remaining = fetchPending(tenant, 10);
        assertThat(remaining).hasSize(2);
        assertThat(remaining.get(0).attempts()).isEqualTo(2);
        assertThat(remaining.get(0).lastError()).isEqualTo("broker still down");
        assertThat(remaining.get(1).attempts()).isZero();
        assertThat(fetchPending(tenant, 1)).hasSize(1);
    }

    @Test
    void lockedMessagesAreSkippedByAConcurrentFetch() throws Exception {
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        List<OutboxMessage> messages = List.of(buildMessage(UUID.randomUUID()), buildMessage(UUID.randomUUID()));
        TenantContext.runWithTenant(tenant, () -> transactions.runInTransaction(() -> outbox.writeMessages(messages)));
        CountDownLatch locked = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);

        CompletableFuture<List<OutboxMessage>> first = CompletableFuture.supplyAsync(() -> TenantContext.callWithTenant(
                tenant,
                () -> transactions.callInTransaction(() -> {
                    List<OutboxMessage> fetched = outbox.fetchPending(1);
                    locked.countDown();
                    awaitLatch(release);
                    return fetched;
                })));
        assertThat(locked.await(10, TimeUnit.SECONDS)).isTrue();
        List<OutboxMessage> second = fetchPending(tenant, 10);
        release.countDown();

        assertThat(first.get(10, TimeUnit.SECONDS))
                .extracting(OutboxMessage::id)
                .containsExactly(messages.get(0).id());
        assertThat(second)
                .extracting(OutboxMessage::id)
                .containsExactly(messages.get(1).id());
    }

    private static void awaitLatch(CountDownLatch latch) {
        try {
            latch.await(10, TimeUnit.SECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }
}
