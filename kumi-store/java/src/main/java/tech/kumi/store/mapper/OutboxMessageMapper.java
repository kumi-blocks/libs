package tech.kumi.store.mapper;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.time.Instant;
import java.time.OffsetDateTime;
import java.util.Map;
import java.util.UUID;
import tech.kumi.store.entity.OutboxMessage;
import tools.jackson.core.type.TypeReference;
import tools.jackson.databind.json.JsonMapper;

public abstract class OutboxMessageMapper {

    private static final JsonMapper JSON = JsonMapper.builder().build();
    private static final TypeReference<Map<String, String>> HEADERS_TYPE = new TypeReference<>() {};

    private OutboxMessageMapper() {}

    public static String toHeadersJson(Map<String, String> headers) {
        return JSON.writeValueAsString(headers == null ? Map.of() : headers);
    }

    public static Map<String, String> toHeaders(String json) {
        return json == null ? Map.of() : JSON.readValue(json, HEADERS_TYPE);
    }

    public static OutboxMessage toMessage(ResultSet row) throws SQLException {
        return OutboxMessage.builder()
                .id(row.getObject("id", UUID.class))
                .tenantId(row.getObject("tenant_id", UUID.class))
                .aggregateType(row.getString("aggregate_type"))
                .aggregateId(row.getString("aggregate_id"))
                .aggregateVersion(row.getLong("aggregate_version"))
                .eventType(row.getString("event_type"))
                .topic(row.getString("topic"))
                .headers(toHeaders(row.getString("headers")))
                .payload(row.getBytes("payload"))
                .createdAt(toInstant(row.getObject("created_at", OffsetDateTime.class)))
                .publishedAt(toInstant(row.getObject("published_at", OffsetDateTime.class)))
                .attempts(row.getInt("attempts"))
                .lastError(row.getString("last_error"))
                .build();
    }

    private static Instant toInstant(OffsetDateTime value) {
        return value == null ? null : value.toInstant();
    }
}
