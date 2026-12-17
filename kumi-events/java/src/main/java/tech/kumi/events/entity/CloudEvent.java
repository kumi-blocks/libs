package tech.kumi.events.entity;

import java.time.Instant;
import java.util.UUID;

public record CloudEvent(
        UUID id,
        String source,
        String type,
        String subject,
        Instant time,
        UUID tenantId,
        String aggregateType,
        long aggregateVersion,
        String dataContentType,
        byte[] data) {}
