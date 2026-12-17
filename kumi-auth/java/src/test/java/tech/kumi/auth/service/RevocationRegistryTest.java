package tech.kumi.auth.service;

import static org.assertj.core.api.Assertions.assertThat;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import tech.kumi.auth.entity.AuthClaims;
import tech.kumi.auth.entity.Revocation;

class RevocationRegistryTest {

    private static final Instant NOW = Instant.parse("2026-12-14T12:00:00Z");
    private static final UUID TENANT = UUID.fromString("01900000-0000-7000-8000-000000000001");
    private static final UUID OTHER_TENANT = UUID.fromString("01900000-0000-7000-8000-000000000002");
    private static final UUID REVOKED_TENANT = UUID.fromString("01900000-0000-7000-8000-000000000003");

    @Test
    void matchesTenantSubjectAndClient() {
        RevocationRegistry registry = new RevocationRegistry(Duration.ofMinutes(20), Clock.fixed(NOW, ZoneOffset.UTC));
        registry.record(new Revocation(TENANT, "user-revoked", "app-revoked", NOW));
        registry.record(new Revocation(REVOKED_TENANT, null, null, NOW));
        Instant before = NOW.minusSeconds(1);
        Instant after = NOW.plusSeconds(1);

        assertThat(registry.isRevoked(buildClaims(TENANT, "user-revoked", "", before)))
                .isTrue();
        assertThat(registry.isRevoked(buildClaims(TENANT, "user-revoked", "", after)))
                .isFalse();
        assertThat(registry.isRevoked(buildClaims(TENANT, "user-revoked", "", NOW)))
                .isFalse();
        assertThat(registry.isRevoked(buildClaims(TENANT, "svc", "app-revoked", before)))
                .isTrue();
        assertThat(registry.isRevoked(buildClaims(TENANT, "user-1", "app-1", before)))
                .isFalse();
        assertThat(registry.isRevoked(buildClaims(OTHER_TENANT, "user-revoked", "", before)))
                .isFalse();
        assertThat(registry.isRevoked(buildClaims(REVOKED_TENANT, "user-1", "", before)))
                .isTrue();
        assertThat(registry.isRevoked(buildClaims(REVOKED_TENANT, "user-1", "", after)))
                .isFalse();
        assertThat(registry.isRevoked(buildClaims(REVOKED_TENANT, "user-1", "", null)))
                .isTrue();
    }

    @Test
    void keepsTheLatestNotBeforeAndForgetsAfterTheLookback() {
        MutableClock clock = new MutableClock(NOW);
        RevocationRegistry registry = new RevocationRegistry(Duration.ofMinutes(20), clock);
        AuthClaims claims = buildClaims(TENANT, "user-1", "", NOW.minusSeconds(30));
        registry.record(new Revocation(TENANT, "user-1", "", NOW));
        registry.record(new Revocation(TENANT, "user-1", "", NOW.minusSeconds(60)));
        assertThat(registry.isRevoked(claims)).isTrue();

        registry.record(new Revocation(TENANT, "stale", "", NOW.minus(Duration.ofMinutes(21))));
        assertThat(registry.countEntries()).isEqualTo(1);

        clock.now = NOW.plus(Duration.ofMinutes(20)).plusSeconds(1);
        assertThat(registry.isRevoked(claims)).isFalse();
        registry.record(new Revocation(OTHER_TENANT, "", "", clock.now));
        assertThat(registry.countEntries()).isEqualTo(1);
    }

    @Test
    void usesTheDefaultLookbackWhenNoneIsGiven() {
        RevocationRegistry registry = new RevocationRegistry(null, Clock.fixed(NOW, ZoneOffset.UTC));
        registry.record(new Revocation(TENANT, "", "", NOW.minus(Duration.ofMinutes(19))));

        assertThat(registry.isRevoked(buildClaims(TENANT, "user-1", "", NOW.minus(Duration.ofMinutes(25)))))
                .isTrue();
    }

    private static AuthClaims buildClaims(UUID tenantId, String subject, String clientId, Instant issuedAt) {
        return new AuthClaims(tenantId, subject, clientId, List.of(), "i", issuedAt, NOW.plusSeconds(300));
    }

    private static final class MutableClock extends Clock {

        private Instant now;

        private MutableClock(Instant now) {
            this.now = now;
        }

        @Override
        public ZoneOffset getZone() {
            return ZoneOffset.UTC;
        }

        @Override
        public Clock withZone(java.time.ZoneId zone) {
            return this;
        }

        @Override
        public Instant instant() {
            return now;
        }
    }
}
