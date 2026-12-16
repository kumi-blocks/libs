package tech.kumi.auth.entity;

import java.time.Instant;
import java.util.List;
import java.util.UUID;

public record AuthClaims(
        UUID tenantId,
        String subject,
        String clientId,
        List<String> scopes,
        String issuer,
        Instant issuedAt,
        Instant expiresAt) {

    public AuthClaims {
        scopes = List.copyOf(scopes);
    }

    public boolean allows(String permission) {
        return permission != null && !permission.isEmpty() && scopes.contains(permission);
    }
}
