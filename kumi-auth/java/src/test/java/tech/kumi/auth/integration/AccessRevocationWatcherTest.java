package tech.kumi.auth.integration;

import static org.assertj.core.api.Assertions.assertThat;
import static org.awaitility.Awaitility.await;

import java.nio.charset.StandardCharsets;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.List;
import java.util.Properties;
import java.util.UUID;
import org.apache.kafka.clients.admin.Admin;
import org.apache.kafka.clients.admin.NewTopic;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.apache.kafka.clients.producer.KafkaProducer;
import org.apache.kafka.clients.producer.ProducerConfig;
import org.apache.kafka.clients.producer.ProducerRecord;
import org.apache.kafka.common.serialization.ByteArraySerializer;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.testcontainers.redpanda.RedpandaContainer;
import tech.kumi.auth.entity.AuthClaims;
import tech.kumi.auth.integration.kafka.AccessRevocationWatcher;
import tech.kumi.auth.service.RevocationRegistry;

class AccessRevocationWatcherTest {

    private static final RedpandaContainer REDPANDA = new RedpandaContainer("redpandadata/redpanda:v26.3.2");
    private static final UUID TENANT = UUID.fromString("01900000-0000-7000-8000-000000000001");
    private static final Duration LOOKBACK = Duration.ofMinutes(20);

    @BeforeAll
    static void startRedpanda() throws Exception {
        REDPANDA.start();
        Properties config = new Properties();
        config.put("bootstrap.servers", REDPANDA.getBootstrapServers());
        try (Admin admin = Admin.create(config)) {
            admin.createTopics(List.of(new NewTopic(AccessRevocationWatcher.DEFAULT_TOPIC, 2, (short) 1)))
                    .all()
                    .get();
        }
    }

    @AfterAll
    static void stopRedpanda() {
        REDPANDA.stop();
    }

    @Test
    void everyWatcherRebuildsRevocationsFromTheLookback() {
        Instant issuedAt = Instant.now().minusSeconds(60);
        publishEvent("kagi.access.revoked.v1", buildPayload("revoked-before-start", Instant.now()));
        RevocationRegistry first = new RevocationRegistry(LOOKBACK, Clock.systemUTC());
        RevocationRegistry second = new RevocationRegistry(LOOKBACK, Clock.systemUTC());
        AccessRevocationWatcher one =
                new AccessRevocationWatcher(REDPANDA.getBootstrapServers(), null, first, LOOKBACK, Clock.systemUTC());
        AccessRevocationWatcher two = new AccessRevocationWatcher(
                REDPANDA.getBootstrapServers(), AccessRevocationWatcher.DEFAULT_TOPIC, second, null, Clock.systemUTC());
        one.start();
        two.start();
        try {
            await().atMost(Duration.ofSeconds(30))
                    .pollInterval(Duration.ofSeconds(1))
                    .untilAsserted(() -> {
                        assertThat(first.isRevoked(buildClaims("revoked-before-start", issuedAt)))
                                .isTrue();
                        assertThat(second.isRevoked(buildClaims("revoked-before-start", issuedAt)))
                                .isTrue();
                    });
            await().atMost(Duration.ofSeconds(30))
                    .pollInterval(Duration.ofSeconds(1))
                    .untilAsserted(() -> {
                        publishEvent("kagi.access.granted.v1", buildPayload("granted", Instant.now()));
                        publishEvent("kagi.access.revoked", buildPayload("revoked-after-start", Instant.now()));
                        assertThat(first.isRevoked(buildClaims("revoked-after-start", issuedAt)))
                                .isTrue();
                        assertThat(second.isRevoked(buildClaims("revoked-after-start", issuedAt)))
                                .isTrue();
                    });
            assertThat(first.isRevoked(buildClaims("granted", issuedAt))).isFalse();
        } finally {
            one.stop();
            two.stop();
        }
        assertThat(one.isRunning()).isFalse();
    }

    @Test
    void handleRecordSkipsOtherTypesAndInvalidPayloads() {
        RevocationRegistry registry = new RevocationRegistry(LOOKBACK, Clock.systemUTC());
        AccessRevocationWatcher watcher = new AccessRevocationWatcher(
                REDPANDA.getBootstrapServers(), null, registry, LOOKBACK, Clock.systemUTC());
        Instant issuedAt = Instant.now().minusSeconds(60);
        String otherTenant =
                "{\"tenant_id\":\"01900000-0000-7000-8000-000000000002\",\"not_before\":\"" + Instant.now() + "\"}";

        watcher.handleRecord(buildRecord("kagi.access.revokedx", buildPayload("user-1", Instant.now())));
        watcher.handleRecord(new ConsumerRecord<>("t", 0, 1, null, null));
        watcher.handleRecord(buildRecord("kagi.access.revoked", "{"));
        watcher.handleRecord(buildRecord("kagi.access.revoked", "{\"tenant_id\":\"" + TENANT + "\"}"));
        watcher.handleRecord(buildRecord("kagi.access.revoked", otherTenant));

        assertThat(registry.isRevoked(buildClaims("user-1", issuedAt))).isFalse();
        assertThat(AccessRevocationWatcher.isAccessRevoked("kagi.access.revoked.v3"))
                .isTrue();
        assertThat(AccessRevocationWatcher.isAccessRevoked(null)).isFalse();
        assertThat(AccessRevocationWatcher.parseRevocation(
                        buildPayload("user-1", Instant.now()).getBytes(StandardCharsets.UTF_8), null))
                .isPresent();
    }

    private static AuthClaims buildClaims(String subject, Instant issuedAt) {
        return new AuthClaims(TENANT, subject, "", List.of(), "i", issuedAt, issuedAt.plusSeconds(300));
    }

    private static String buildPayload(String subject, Instant notBefore) {
        return "{\"tenant_id\":\"" + TENANT + "\",\"subject\":\"" + subject + "\",\"not_before\":\"" + notBefore
                + "\"}";
    }

    private static ConsumerRecord<byte[], byte[]> buildRecord(String type, String payload) {
        ConsumerRecord<byte[], byte[]> record =
                new ConsumerRecord<>("t", 0, 0, null, payload.getBytes(StandardCharsets.UTF_8));
        record.headers().add("ce_type", type.getBytes(StandardCharsets.UTF_8));
        record.headers().add("ce_tenantid", TENANT.toString().getBytes(StandardCharsets.UTF_8));
        return record;
    }

    private static void publishEvent(String type, String payload) {
        Properties config = new Properties();
        config.put(ProducerConfig.BOOTSTRAP_SERVERS_CONFIG, REDPANDA.getBootstrapServers());
        config.put(ProducerConfig.KEY_SERIALIZER_CLASS_CONFIG, ByteArraySerializer.class);
        config.put(ProducerConfig.VALUE_SERIALIZER_CLASS_CONFIG, ByteArraySerializer.class);
        try (KafkaProducer<byte[], byte[]> producer = new KafkaProducer<>(config)) {
            ProducerRecord<byte[], byte[]> record = new ProducerRecord<>(
                    AccessRevocationWatcher.DEFAULT_TOPIC,
                    TENANT.toString().getBytes(StandardCharsets.UTF_8),
                    payload.getBytes(StandardCharsets.UTF_8));
            record.headers().add("ce_type", type.getBytes(StandardCharsets.UTF_8));
            record.headers().add("ce_id", UUID.randomUUID().toString().getBytes(StandardCharsets.UTF_8));
            record.headers().add("ce_tenantid", TENANT.toString().getBytes(StandardCharsets.UTF_8));
            producer.send(record);
            producer.flush();
        }
    }
}
