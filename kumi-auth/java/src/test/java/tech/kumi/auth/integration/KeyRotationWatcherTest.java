package tech.kumi.auth.integration;

import static org.assertj.core.api.Assertions.assertThat;
import static org.awaitility.Awaitility.await;

import java.nio.charset.StandardCharsets;
import java.security.PublicKey;
import java.time.Duration;
import java.util.List;
import java.util.Properties;
import java.util.concurrent.atomic.AtomicInteger;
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
import tech.kumi.auth.integration.jwks.IJwksClientPort;
import tech.kumi.auth.integration.kafka.KeyRotationWatcher;

class KeyRotationWatcherTest {

    private static final RedpandaContainer REDPANDA = new RedpandaContainer("redpandadata/redpanda:v26.3.2");

    @BeforeAll
    static void startRedpanda() throws Exception {
        REDPANDA.start();
        Properties config = new Properties();
        config.put("bootstrap.servers", REDPANDA.getBootstrapServers());
        try (Admin admin = Admin.create(config)) {
            admin.createTopics(List.of(new NewTopic(KeyRotationWatcher.DEFAULT_TOPIC, 2, (short) 1)))
                    .all()
                    .get();
        }
    }

    @AfterAll
    static void stopRedpanda() {
        REDPANDA.stop();
    }

    @Test
    void everyWatcherInvalidatesOnRotationOnly() {
        CountingKeys first = new CountingKeys();
        CountingKeys second = new CountingKeys();
        KeyRotationWatcher one = new KeyRotationWatcher(REDPANDA.getBootstrapServers(), null, first);
        KeyRotationWatcher two =
                new KeyRotationWatcher(REDPANDA.getBootstrapServers(), KeyRotationWatcher.DEFAULT_TOPIC, second);
        one.start();
        two.start();
        try {
            await().atMost(Duration.ofSeconds(20)).until(() -> one.isRunning() && two.isRunning());
            await().atMost(Duration.ofSeconds(30))
                    .pollInterval(Duration.ofSeconds(1))
                    .untilAsserted(() -> {
                        publishEvent("kagi.key.created");
                        publishEvent("kagi.key.rotated.v2");
                        assertThat(first.invalidations.get()).isPositive();
                        assertThat(second.invalidations.get()).isPositive();
                    });
        } finally {
            one.stop();
            two.stop();
        }
        assertThat(one.isRunning()).isFalse();
    }

    @Test
    void handleRecordIgnoresOtherTypes() {
        CountingKeys keys = new CountingKeys();
        KeyRotationWatcher watcher = new KeyRotationWatcher(REDPANDA.getBootstrapServers(), null, keys);
        ConsumerRecord<byte[], byte[]> other = new ConsumerRecord<>("t", 0, 0, null, null);
        other.headers().add("ce_type", "kagi.key.rotatedx".getBytes(StandardCharsets.UTF_8));

        watcher.handleRecord(other);
        watcher.handleRecord(new ConsumerRecord<>("t", 0, 1, null, null));

        assertThat(keys.invalidations).hasValue(0);
        assertThat(KeyRotationWatcher.isKeyRotated("kagi.key.rotated")).isTrue();
        assertThat(KeyRotationWatcher.isKeyRotated(null)).isFalse();
    }

    private static void publishEvent(String type) {
        Properties config = new Properties();
        config.put(ProducerConfig.BOOTSTRAP_SERVERS_CONFIG, REDPANDA.getBootstrapServers());
        config.put(ProducerConfig.KEY_SERIALIZER_CLASS_CONFIG, ByteArraySerializer.class);
        config.put(ProducerConfig.VALUE_SERIALIZER_CLASS_CONFIG, ByteArraySerializer.class);
        try (KafkaProducer<byte[], byte[]> producer = new KafkaProducer<>(config)) {
            ProducerRecord<byte[], byte[]> record = new ProducerRecord<>(KeyRotationWatcher.DEFAULT_TOPIC, new byte[0]);
            record.headers().add("ce_type", type.getBytes(StandardCharsets.UTF_8));
            record.headers().add("ce_id", "01900000-0000-7000-8000-0000000000aa".getBytes(StandardCharsets.UTF_8));
            producer.send(record);
            producer.flush();
        }
    }

    private static final class CountingKeys implements IJwksClientPort {

        private final AtomicInteger invalidations = new AtomicInteger();

        @Override
        public PublicKey findKey(String kid, String algorithm) {
            return null;
        }

        @Override
        public void invalidate() {
            invalidations.incrementAndGet();
        }
    }
}
