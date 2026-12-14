package tech.kumi.events.service;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.charset.StandardCharsets;
import java.time.Clock;
import java.time.Duration;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.CopyOnWriteArrayList;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.apache.kafka.clients.producer.Producer;
import org.apache.kafka.common.header.Header;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import tech.kumi.events.entity.EventConsumerConfig;
import tech.kumi.events.mapper.CloudEventRecordMapper;
import tech.kumi.events.repository.InboxRepository;
import tech.kumi.events.support.EventsFixture;
import tech.kumi.events.support.PostgresTestDatabase;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;
import tech.kumi.tenancy.service.EventTenantService;

class EventConsumerIntegrationTest extends EventsFixture {

    private final Producer<byte[], byte[]> producer = BROKER.createProducer();
    private final Tenant one = PostgresTestDatabase.newTenant(PostgresTestDatabase.SCHEMA_ONE);
    private final EventConsumerFactory factory = new EventConsumerFactory(
            List.of(BROKER.getBootstrapServers()),
            producer,
            new PostgresEventDeduper(transactions, new InboxRepository(dataSource)),
            new EventTenantService(id -> {
                if (!id.equals(one.id())) {
                    throw new IllegalStateException("unexpected tenant " + id);
                }
                return one;
            }),
            Clock.systemUTC(),
            true);
    private final OutboxRelayService relay =
            new OutboxRelayService(transactions, outbox, lockRepository, producer, SOURCE, 100, Duration.ofSeconds(10));
    private KafkaEventConsumer consumer;

    @AfterEach
    void stopConsumer() {
        if (consumer != null) {
            consumer.stop();
        }
        producer.close();
    }

    @Test
    void reprocessedEventDoesNotRepeatTheEffectAndRunsInTheTenant() {
        String topic = "kumi.it.dedup";
        String group = "it-dedup";
        BROKER.createTopic(topic, 1);
        writeOutbox(one, buildMessage(topic, "a", 1));
        relay.relayPending(one);
        List<String> effects = new CopyOnWriteArrayList<>();
        consumer = factory.createConsumer(
                EventConsumerConfig.builder().name(group).topics(List.of(topic)).build(), event -> {
                    Map<String, Object> scope = jdbc.queryForMap(
                            "SELECT current_schema() AS schema, current_setting('kumi.tenant_id') AS tenant");
                    effects.add(TenantContext.requireTenant().schema() + " " + scope.get("schema") + " "
                            + scope.get("tenant") + " " + event.id() + " "
                            + new String(event.data(), StandardCharsets.UTF_8));
                });
        assertThat(consumer.isAutoStartup()).isTrue();
        consumer.start();
        waitFor("first effect", () -> effects.size() == 1);

        TenantContext.runWithTenant(
                one,
                () -> transactions.runInTransaction(
                        () -> jdbc.update("UPDATE outbox SET published_at = NULL WHERE topic = ?", topic)));
        relay.relayPending(one);
        writeOutbox(one, buildMessage(topic, "a", 2));
        relay.relayPending(one);
        waitFor("committed offset", () -> BROKER.readCommittedOffset(group, topic) == 3);

        assertThat(effects).hasSize(2);
        assertThat(effects.getFirst())
                .startsWith("tenant_one tenant_one " + one.id())
                .endsWith("a@1");
        assertThat(effects.get(1)).endsWith("a@2");
        List<ConsumerRecord<byte[], byte[]>> records = BROKER.readRecords(topic, 3);
        UUID first = CloudEventRecordMapper.toCloudEvent(
                        records.get(0).headers(), records.get(0).value())
                .id();
        UUID second = CloudEventRecordMapper.toCloudEvent(
                        records.get(1).headers(), records.get(1).value())
                .id();
        assertThat(first).isEqualTo(second);
        assertThat(TenantContext.callWithTenant(
                        one,
                        () -> transactions.callInTransaction(() -> jdbc.queryForObject(
                                "SELECT count(*) FROM inbox WHERE consumer = ?", Integer.class, group))))
                .isEqualTo(2);
    }

    @Test
    void persistentFailureReachesTheDeadLetterTopicAndCommits() {
        String topic = "kumi.it.poison";
        String group = "it-poison";
        BROKER.createTopic(topic, 1);
        writeOutbox(one, buildMessage(topic, "a", 1), buildMessage(topic, "a", 2));
        relay.relayPending(one);
        List<String> attempts = new CopyOnWriteArrayList<>();
        consumer = factory.createConsumer(
                EventConsumerConfig.builder()
                        .name(group)
                        .topics(List.of(topic))
                        .maxAttempts(3)
                        .initialBackoff(Duration.ofMillis(10))
                        .build(),
                event -> {
                    attempts.add(new String(event.data(), StandardCharsets.UTF_8));
                    if (event.aggregateVersion() == 1) {
                        throw new IllegalStateException("projection rejected");
                    }
                });
        consumer.start();
        waitFor("committed offset", () -> BROKER.readCommittedOffset(group, topic) == 2);
        consumer.stop();

        assertThat(attempts).containsExactly("a@1", "a@1", "a@1", "a@2");
        ConsumerRecord<byte[], byte[]> dead =
                BROKER.readRecords(topic + EventProcessor.DEAD_LETTER_SUFFIX, 1).getFirst();
        assertThat(new String(dead.value(), StandardCharsets.UTF_8)).isEqualTo("a@1");
        assertThat(new String(dead.key(), StandardCharsets.UTF_8)).isEqualTo(one.id() + ":a");
        Map<String, String> headers = new HashMap<>();
        for (Header header : dead.headers()) {
            headers.put(header.key(), new String(header.value(), StandardCharsets.UTF_8));
        }
        assertThat(headers)
                .containsEntry(EventProcessor.HEADER_DEAD_LETTER_REASON, "projection rejected")
                .containsEntry(EventProcessor.HEADER_DEAD_LETTER_ATTEMPTS, "3")
                .containsEntry(EventProcessor.HEADER_DEAD_LETTER_CONSUMER, group)
                .containsEntry(EventProcessor.HEADER_DEAD_LETTER_OFFSET, "0");
        assertThat(TenantContext.callWithTenant(
                        one,
                        () -> transactions.callInTransaction(() -> jdbc.queryForObject(
                                "SELECT count(*) FROM inbox WHERE consumer = ?", Integer.class, group))))
                .isEqualTo(1);
    }

    @Test
    void relayWorkerPublishesUntilStopped() {
        String topic = "kumi.it.worker";
        BROKER.createTopic(topic, 1);
        OutboxRelayWorker worker =
                new OutboxRelayWorker(relay, () -> List.of(one), Duration.ofMillis(50), Duration.ofSeconds(5), true);
        assertThat(worker.isAutoStartup()).isTrue();
        worker.start();
        worker.start();
        try {
            writeOutbox(one, buildMessage(topic, "w", 1));
            waitFor("published", () -> countPending(one, topic) == 0);
            assertThat(worker.isRunning()).isTrue();
        } finally {
            worker.stop();
            worker.stop();
        }
        assertThat(worker.isRunning()).isFalse();
        writeOutbox(one, buildMessage(topic, "w", 2));
        worker.runOnce();
        assertThat(countPending(one, topic)).isZero();
        assertThat(BROKER.readRecords(topic, 2)).hasSize(2);
    }
}
