package tech.kumi.auth.entity;

import java.time.Instant;
import java.util.UUID;

public record Revocation(UUID tenantId, String subject, String clientId, Instant notBefore) {

    public Revocation {
        subject = subject == null ? "" : subject;
        clientId = clientId == null ? "" : clientId;
    }

    public boolean isTenantWide() {
        return subject.isEmpty() && clientId.isEmpty();
    }
}
