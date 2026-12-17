package tech.kumi.store.repository;

import java.sql.Array;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.SQLException;
import java.sql.Types;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.Collection;
import java.util.List;
import java.util.Objects;
import java.util.UUID;
import javax.sql.DataSource;
import lombok.extern.slf4j.Slf4j;
import org.springframework.jdbc.core.BatchPreparedStatementSetter;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.transaction.support.TransactionSynchronizationManager;
import tech.kumi.core.id.UuidV7Generator;
import tech.kumi.store.entity.OutboxMessage;
import tech.kumi.store.exception.InvalidOutboxMessageException;
import tech.kumi.store.exception.OutboxMessageNotFoundException;
import tech.kumi.store.mapper.OutboxMessageMapper;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;

@Slf4j
public class OutboxRepository {

    private static final String INSERT_MESSAGE = """
            INSERT INTO outbox
                (id, tenant_id, aggregate_type, aggregate_id, aggregate_version, event_type, topic, headers, payload, created_at)
            VALUES (?, ?, ?, ?, ?, ?, ?, ?::jsonb, ?, COALESCE(?, now()))""";

    private static final String SELECT_PENDING = """
            SELECT id, tenant_id, aggregate_type, aggregate_id, aggregate_version, event_type, topic,
                headers, payload, created_at, published_at, attempts, COALESCE(last_error, '') AS last_error
            FROM outbox
            WHERE published_at IS NULL
            ORDER BY created_at, id
            LIMIT ?
            FOR UPDATE SKIP LOCKED""";

    private static final String MARK_PUBLISHED = "UPDATE outbox SET published_at = now() WHERE id = ANY(?)";
    private static final String MARK_FAILED = "UPDATE outbox SET attempts = attempts + 1, last_error = ? WHERE id = ?";

    private final JdbcTemplate jdbcTemplate;
    private final UuidV7Generator uuidGenerator;

    public OutboxRepository(DataSource dataSource, UuidV7Generator uuidGenerator) {
        this.jdbcTemplate = new JdbcTemplate(dataSource);
        this.uuidGenerator = uuidGenerator;
    }

    public void writeMessages(OutboxMessage... messages) {
        writeMessages(List.of(messages));
    }

    public void writeMessages(List<OutboxMessage> messages) {
        Tenant tenant = TenantContext.requireTenant();
        List<OutboxMessage> prepared = new ArrayList<>(messages.size());
        for (OutboxMessage message : messages) {
            validateMessage(message, tenant.id());
            prepared.add(message.toBuilder()
                    .id(message.id() == null ? uuidGenerator.generate() : message.id())
                    .tenantId(tenant.id())
                    .build());
        }
        if (prepared.isEmpty()) {
            return;
        }
        requireTransaction();
        jdbcTemplate.batchUpdate(INSERT_MESSAGE, new BatchPreparedStatementSetter() {
            @Override
            public void setValues(PreparedStatement statement, int i) throws SQLException {
                bindMessage(statement, prepared.get(i));
            }

            @Override
            public int getBatchSize() {
                return prepared.size();
            }
        });
        log.debug("[c=OutboxRepository][m=writeMessages] Messages written - count={}", prepared.size());
    }

    public List<OutboxMessage> fetchPending(int limit) {
        if (limit <= 0) {
            throw new IllegalArgumentException("outbox: fetch pending: limit must be positive, got " + limit);
        }
        requireTransaction();
        return jdbcTemplate.query(SELECT_PENDING, (row, rowNum) -> OutboxMessageMapper.toMessage(row), limit);
    }

    public void markPublished(Collection<UUID> messageIds) {
        if (messageIds.isEmpty()) {
            return;
        }
        requireTransaction();
        int updated = jdbcTemplate.execute((Connection connection) -> {
            try (PreparedStatement statement = connection.prepareStatement(MARK_PUBLISHED)) {
                Array ids = connection.createArrayOf("uuid", messageIds.toArray());
                statement.setArray(1, ids);
                return statement.executeUpdate();
            }
        });
        if (updated != messageIds.size()) {
            throw new OutboxMessageNotFoundException(
                    "marked " + updated + " of " + messageIds.size() + " as published");
        }
    }

    public void markFailed(UUID messageId, Throwable cause) {
        requireTransaction();
        String lastError = cause == null ? "" : Objects.requireNonNullElse(cause.getMessage(), cause.toString());
        if (jdbcTemplate.update(MARK_FAILED, lastError, messageId) == 0) {
            throw new OutboxMessageNotFoundException(String.valueOf(messageId));
        }
    }

    private static void bindMessage(PreparedStatement statement, OutboxMessage message) throws SQLException {
        statement.setObject(1, message.id());
        statement.setObject(2, message.tenantId());
        statement.setString(3, message.aggregateType());
        statement.setString(4, message.aggregateId());
        statement.setLong(5, message.aggregateVersion());
        statement.setString(6, message.eventType());
        statement.setString(7, message.topic());
        statement.setString(8, OutboxMessageMapper.toHeadersJson(message.headers()));
        statement.setBytes(9, message.payload());
        if (message.createdAt() == null) {
            statement.setNull(10, Types.TIMESTAMP_WITH_TIMEZONE);
        } else {
            statement.setObject(10, message.createdAt().atOffset(ZoneOffset.UTC), Types.TIMESTAMP_WITH_TIMEZONE);
        }
    }

    private static void validateMessage(OutboxMessage message, UUID tenantId) {
        if (message.tenantId() != null && !message.tenantId().equals(tenantId)) {
            throw new InvalidOutboxMessageException("tenant_id differs from the tenant in context");
        }
        if (isBlank(message.aggregateType())
                || isBlank(message.aggregateId())
                || isBlank(message.eventType())
                || isBlank(message.topic())) {
            throw new InvalidOutboxMessageException("aggregate_type, aggregate_id, event_type and topic are required");
        }
    }

    private static boolean isBlank(String value) {
        return value == null || value.isEmpty();
    }

    private static void requireTransaction() {
        if (!TransactionSynchronizationManager.isActualTransactionActive()) {
            throw new IllegalStateException("outbox: must run inside a tenant transaction");
        }
    }
}
