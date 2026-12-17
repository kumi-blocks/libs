package tech.kumi.store.repository;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatCode;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.mockito.Mockito.mock;

import java.time.Clock;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.function.UnaryOperator;
import javax.sql.DataSource;
import org.junit.jupiter.api.Test;
import tech.kumi.core.error.KumiException;
import tech.kumi.core.id.UuidV7Generator;
import tech.kumi.store.entity.OutboxMessage;
import tech.kumi.store.exception.InvalidOutboxMessageException;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;

class OutboxRepositoryTest {

    private final OutboxRepository repository =
            new OutboxRepository(mock(DataSource.class), new UuidV7Generator(Clock.systemUTC()));
    private final Tenant tenant = new Tenant(UUID.randomUUID(), "acme");
    private final OutboxMessage valid = OutboxMessage.builder()
            .aggregateType("account")
            .aggregateId("1")
            .eventType("created")
            .topic("t")
            .build();

    @Test
    void writeWithoutTenantFails() {
        assertThatThrownBy(() -> repository.writeMessages(valid))
                .isInstanceOfSatisfying(
                        KumiException.class,
                        error -> assertThat(error.getCode()).isEqualTo("KUMI-0013"));
    }

    @Test
    void writeRejectsInvalidMessages() {
        Map<String, UnaryOperator<OutboxMessage.OutboxMessageBuilder>> cases = Map.of(
                "other tenant", builder -> builder.tenantId(UUID.randomUUID()),
                "no aggregate type", builder -> builder.aggregateType(""),
                "no aggregate id", builder -> builder.aggregateId(null),
                "no event type", builder -> builder.eventType(""),
                "no topic", builder -> builder.topic(""));
        TenantContext.runWithTenant(
                tenant,
                () -> cases.forEach((name, mutate) -> {
                    OutboxMessage invalid = mutate.apply(valid.toBuilder()).build();
                    assertThatThrownBy(() -> repository.writeMessages(invalid))
                            .as(name)
                            .isInstanceOf(InvalidOutboxMessageException.class);
                }));
    }

    @Test
    void writeWithoutMessagesDoesNothing() {
        TenantContext.runWithTenant(
                tenant,
                () -> assertThatCode(() -> repository.writeMessages(List.of())).doesNotThrowAnyException());
    }

    @Test
    void outboxOperationsRequireATransaction() {
        assertThatThrownBy(() -> repository.fetchPending(0)).isInstanceOf(IllegalArgumentException.class);
        assertThatThrownBy(() -> repository.fetchPending(10)).isInstanceOf(IllegalStateException.class);
        assertThatThrownBy(() -> repository.markFailed(UUID.randomUUID(), null))
                .isInstanceOf(IllegalStateException.class);
        assertThatCode(() -> repository.markPublished(List.of())).doesNotThrowAnyException();
        TenantContext.runWithTenant(
                tenant,
                () -> assertThatThrownBy(() -> repository.writeMessages(valid))
                        .isInstanceOf(IllegalStateException.class));
    }
}
