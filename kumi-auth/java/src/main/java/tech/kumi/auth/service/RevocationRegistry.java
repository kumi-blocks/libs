package tech.kumi.auth.service;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.ConcurrentHashMap;
import tech.kumi.auth.entity.AuthClaims;
import tech.kumi.auth.entity.Revocation;

public class RevocationRegistry {

    public static final Duration DEFAULT_LOOKBACK = Duration.ofMinutes(20);

    private final Duration lookback;
    private final Clock clock;
    private final Map<EntryKey, Instant> entries = new ConcurrentHashMap<>();

    public RevocationRegistry(Duration lookback, Clock clock) {
        this.lookback = lookback == null || !lookback.isPositive() ? DEFAULT_LOOKBACK : lookback;
        this.clock = clock;
    }

    public void record(Revocation revocation) {
        Instant now = clock.instant();
        entries.values().removeIf(notBefore -> isExpired(notBefore, now));
        if (isExpired(revocation.notBefore(), now)) {
            return;
        }
        for (EntryKey key : buildKeys(revocation)) {
            entries.merge(key, revocation.notBefore(), (current, added) -> added.isAfter(current) ? added : current);
        }
    }

    public boolean isRevoked(AuthClaims claims) {
        Instant now = clock.instant();
        List<EntryKey> candidates = new ArrayList<>();
        candidates.add(new EntryKey(claims.tenantId(), "", ""));
        if (!claims.subject().isEmpty()) {
            candidates.add(new EntryKey(claims.tenantId(), claims.subject(), ""));
        }
        if (!claims.clientId().isEmpty()) {
            candidates.add(new EntryKey(claims.tenantId(), "", claims.clientId()));
        }
        return candidates.stream().anyMatch(key -> matches(key, claims.issuedAt(), now));
    }

    int countEntries() {
        return entries.size();
    }

    private boolean matches(EntryKey key, Instant issuedAt, Instant now) {
        Instant notBefore = entries.get(key);
        return notBefore != null && !isExpired(notBefore, now) && (issuedAt == null || issuedAt.isBefore(notBefore));
    }

    private boolean isExpired(Instant notBefore, Instant now) {
        return now.isAfter(notBefore.plus(lookback));
    }

    private static List<EntryKey> buildKeys(Revocation revocation) {
        if (revocation.isTenantWide()) {
            return List.of(new EntryKey(revocation.tenantId(), "", ""));
        }
        List<EntryKey> keys = new ArrayList<>();
        if (!revocation.subject().isEmpty()) {
            keys.add(new EntryKey(revocation.tenantId(), revocation.subject(), ""));
        }
        if (!revocation.clientId().isEmpty()) {
            keys.add(new EntryKey(revocation.tenantId(), "", revocation.clientId()));
        }
        return keys;
    }

    private record EntryKey(UUID tenantId, String subject, String clientId) {}
}
