package tech.kumi.store.entity;

import java.time.Instant;
import java.util.Map;
import java.util.UUID;
import lombok.Builder;

@Builder(toBuilder = true)
public record OutboxMessage(
        UUID id,
        UUID tenantId,
        String aggregateType,
        String aggregateId,
        long aggregateVersion,
        String eventType,
        String topic,
        Map<String, String> headers,
        byte[] payload,
        Instant createdAt,
        Instant publishedAt,
        int attempts,
        String lastError) {}
