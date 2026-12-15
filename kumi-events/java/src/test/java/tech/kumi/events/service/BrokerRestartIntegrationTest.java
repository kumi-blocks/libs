package tech.kumi.events.service;

import java.nio.charset.StandardCharsets;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.BooleanSupplier;
import org.apache.kafka.clients.producer.KafkaProducer;
import org.apache.kafka.clients.producer.Producer;
import org.apache.kafka.clients.producer.ProducerConfig;
import org.apache.kafka.common.serialization.ByteArraySerializer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import tech.kumi.events.entity.EventConsumerConfig;
import tech.kumi.events.mapper.CloudEventRecordMapper;
import tech.kumi.events.support.RestartableKafkaBroker;
import tech.kumi.store.entity.OutboxMessage;
import tech.kumi.tenancy.entity.Tenant;
import tech.kumi.tenancy.service.EventTenantService;

class BrokerRestartIntegrationTest {

    private static final String TOPIC = "kumi.it.restart";
    private static final String GROUP = "it-restart";

    private final RestartableKafkaBroker broker = new RestartableKafkaBroker();
    private final Tenant tenant = new Tenant(UUID.randomUUID(), "tenant_one");
    private final Set<UUID> handled = ConcurrentHashMap.newKeySet();
    private Producer<byte[], byte[]> producer;
    private KafkaEventConsumer consumer;

    @AfterEach
    void stopAll() {
        if (consumer != null) {
            consumer.stop();
        }
        if (producer != null) {
            producer.close();
        }
        broker.close();
    }

    @Test
    void consumerResumesAfterTheBrokerRestarts() {
        broker.createTopic(TOPIC, 3);
        producer = createProducer();
        consumer = createConsumer();
        consumer.start();
        publishEvents(6);
        waitFor("events before restart", Duration.ofSeconds(30), () -> handled.size() == 6);

        broker.restartBroker(Duration.ofSeconds(10));
        pause(Duration.ofSeconds(15));
        publishEvents(6);

        waitFor("events after restart", Duration.ofSeconds(90), () -> handled.size() == 12);
        waitFor("committed offsets", Duration.ofSeconds(30), () -> broker.readCommittedOffset(GROUP, TOPIC) == 12);
    }

    private KafkaEventConsumer createConsumer() {
        EventConsumerFactory factory = new EventConsumerFactory(
                List.of(broker.getBootstrapServers()),
                producer,
                (consumerName, eventId, effect) -> {
                    effect.run();
                    return false;
                },
                new EventTenantService(id -> tenant),
                Clock.systemUTC(),
                true);
        return factory.createConsumer(
                EventConsumerConfig.builder().name(GROUP).topics(List.of(TOPIC)).build(),
                event -> handled.add(event.id()));
    }

    private Producer<byte[], byte[]> createProducer() {
        return new KafkaProducer<>(
                Map.of(
                        ProducerConfig.BOOTSTRAP_SERVERS_CONFIG,
                        broker.getBootstrapServers(),
                        ProducerConfig.ACKS_CONFIG,
                        "all",
                        ProducerConfig.DELIVERY_TIMEOUT_MS_CONFIG,
                        120000),
                new ByteArraySerializer(),
                new ByteArraySerializer());
    }

    private void publishEvents(int count) {
        for (int i = 0; i < count; i++) {
            OutboxMessage message = OutboxMessage.builder()
                    .id(UUID.randomUUID())
                    .tenantId(tenant.id())
                    .aggregateType("tenant")
                    .aggregateId("t-" + i)
                    .aggregateVersion(1)
                    .eventType("hashira.tenant.changed.v1")
                    .topic(TOPIC)
                    .payload(("t-" + i).getBytes(StandardCharsets.UTF_8))
                    .createdAt(Instant.now())
                    .build();
            producer.send(CloudEventRecordMapper.toProducerRecord("kumi/control-hashira", message));
        }
        producer.flush();
    }

    private static void pause(Duration duration) {
        try {
            Thread.sleep(duration);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new AssertionError(e);
        }
    }

    private static void waitFor(String what, Duration timeout, BooleanSupplier condition) {
        long deadline = System.nanoTime() + timeout.toNanos();
        while (!condition.getAsBoolean()) {
            if (System.nanoTime() > deadline) {
                throw new AssertionError("timed out waiting for " + what);
            }
            try {
                Thread.sleep(100);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new AssertionError(e);
            }
        }
    }
}
