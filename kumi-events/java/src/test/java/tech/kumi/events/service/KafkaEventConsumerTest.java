package tech.kumi.events.service;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.charset.StandardCharsets;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.Iterator;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.UUID;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.atomic.AtomicReference;
import java.util.function.BooleanSupplier;
import java.util.function.Supplier;
import org.apache.kafka.clients.consumer.CloseOptions;
import org.apache.kafka.clients.consumer.Consumer;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.apache.kafka.clients.consumer.ConsumerRecords;
import org.apache.kafka.clients.consumer.MockConsumer;
import org.apache.kafka.clients.consumer.OffsetAndMetadata;
import org.apache.kafka.clients.producer.MockProducer;
import org.apache.kafka.clients.producer.ProducerRecord;
import org.apache.kafka.common.KafkaException;
import org.apache.kafka.common.TopicPartition;
import org.apache.kafka.common.record.TimestampType;
import org.apache.kafka.common.serialization.ByteArraySerializer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import tech.kumi.events.entity.ConsumerRecoveryConfig;
import tech.kumi.events.entity.EventConsumerConfig;
import tech.kumi.events.mapper.CloudEventRecordMapper;
import tech.kumi.store.entity.OutboxMessage;
import tech.kumi.tenancy.entity.Tenant;
import tech.kumi.tenancy.service.EventTenantService;

class KafkaEventConsumerTest {

    private static final String TOPIC = "hashira.tenant.v1";
    private static final TopicPartition PARTITION = new TopicPartition(TOPIC, 0);
    private static final Tenant TENANT = new Tenant(UUID.randomUUID(), "acme");

    private final MockProducer<byte[], byte[]> producer =
            new MockProducer<>(true, null, new ByteArraySerializer(), new ByteArraySerializer());
    private final Set<UUID> done = ConcurrentHashMap.newKeySet();
    private final IEventDeduper deduper = (consumer, eventId, effect) -> {
        if (done.contains(eventId)) {
            return true;
        }
        effect.run();
        done.add(eventId);
        return false;
    };
    private final List<String> handled = new CopyOnWriteArrayList<>();
    private final List<MockConsumer<byte[], byte[]>> created = new CopyOnWriteArrayList<>();
    private final CountDownLatch release = new CountDownLatch(1);
    private KafkaEventConsumer consumer;

    @AfterEach
    void stopConsumer() {
        release.countDown();
        if (consumer != null) {
            consumer.stop();
        }
    }

    @Test
    void stalledClientIsRecreatedAndTheRecordsAreConsumed() {
        List<ConsumerRecord<byte[], byte[]>> records = List.of(buildRecord(0), buildRecord(1), buildRecord(2));
        consumer = buildConsumer(
                sequence(() -> stuckClient(3), () -> workingClient(records)),
                event -> handled.add(new String(event.data(), StandardCharsets.UTF_8)),
                ConsumerRecoveryConfig.builder()
                        .stallTimeout(Duration.ofMillis(300))
                        .checkInterval(Duration.ofMillis(50))
                        .build());

        consumer.start();

        waitFor("records after recreation", () -> handled.size() == 3);
        assertThat(handled).containsExactly("r0", "r1", "r2");
        assertThat(consumer.getRecreations()).isEqualTo(1);
        assertThat(created.getFirst().closed()).isTrue();
        waitFor("commit", () -> committedOffset(created.get(1)) == 3);
    }

    @Test
    void consumerWithoutLagIsNotRecreated() throws InterruptedException {
        consumer = buildConsumer(
                sequence(() -> stuckClient(0)),
                event -> handled.add("unexpected"),
                ConsumerRecoveryConfig.builder()
                        .stallTimeout(Duration.ofMillis(200))
                        .checkInterval(Duration.ofMillis(20))
                        .build());

        consumer.start();
        Thread.sleep(600);

        assertThat(consumer.getRecreations()).isZero();
        assertThat(created).hasSize(1);
    }

    @Test
    void clientFailureRecreatesWithBackoffThatResetsAfterProgress() {
        List<Integer> attemptsSeen = new CopyOnWriteArrayList<>();
        AtomicReference<KafkaEventConsumer> self = new AtomicReference<>();
        Supplier<Consumer<byte[], byte[]>> clients = sequence(
                () -> failingClient(),
                () -> failingClient(),
                () -> workingThenFailingClient(buildRecord(0)),
                () -> workingClient(List.of(buildRecord(1))));
        consumer = buildConsumer(
                () -> {
                    if (self.get() != null) {
                        attemptsSeen.add(self.get().getAttempts());
                    }
                    return clients.get();
                },
                event -> handled.add(new String(event.data(), StandardCharsets.UTF_8)),
                ConsumerRecoveryConfig.builder()
                        .initialBackoff(Duration.ofMillis(20))
                        .maxBackoff(Duration.ofMillis(60))
                        .build());
        self.set(consumer);

        consumer.start();

        waitFor("records", () -> handled.size() == 2);
        assertThat(handled).containsExactly("r0", "r1");
        assertThat(attemptsSeen).containsExactly(0, 1, 2, 1);
        assertThat(consumer.getRecreations()).isEqualTo(3);
    }

    @Test
    void backoffDoublesFromFiveSecondsUpToOneMinute() {
        consumer = buildConsumer(
                sequence(() -> stuckClient(0)),
                event -> {},
                ConsumerRecoveryConfig.builder().build());

        assertThat(List.of(1, 2, 3, 4, 5, 9).stream().map(consumer::computeBackoff))
                .containsExactly(
                        Duration.ofSeconds(5),
                        Duration.ofSeconds(10),
                        Duration.ofSeconds(20),
                        Duration.ofSeconds(40),
                        Duration.ofSeconds(60),
                        Duration.ofSeconds(60));
    }

    @Test
    void handlerFailureGoesToTheDeadLetterTopicWithoutRecreatingTheClient() {
        consumer = buildConsumer(
                sequence(() -> workingClient(List.of(buildRecord(0), buildRecord(1)))),
                event -> {
                    handled.add(new String(event.data(), StandardCharsets.UTF_8));
                    if (event.data()[1] == '0') {
                        throw new IllegalStateException("poison");
                    }
                },
                ConsumerRecoveryConfig.builder()
                        .initialBackoff(Duration.ofMillis(10))
                        .build());

        consumer.start();

        waitFor("commit after dead letter", () -> committedOffset(created.getFirst()) == 2);
        assertThat(handled).containsExactly("r0", "r0", "r1");
        assertThat(producer.history())
                .singleElement()
                .extracting(ProducerRecord::topic)
                .isEqualTo(TOPIC + EventProcessor.DEAD_LETTER_SUFFIX);
        assertThat(consumer.getRecreations()).isZero();
        assertThat(created).hasSize(1);
    }

    @Test
    void clientThatNeverClosesDoesNotBlockTheRecreation() {
        long started = System.nanoTime();
        consumer = buildConsumer(
                sequence(() -> failingClientThatNeverCloses(), () -> workingClient(List.of(buildRecord(0)))),
                event -> handled.add(new String(event.data(), StandardCharsets.UTF_8)),
                ConsumerRecoveryConfig.builder()
                        .closeTimeout(Duration.ofMillis(100))
                        .initialBackoff(Duration.ofMillis(10))
                        .build());

        consumer.start();

        waitFor("record after the stuck close", () -> handled.size() == 1);
        assertThat(Duration.ofNanos(System.nanoTime() - started)).isLessThan(Duration.ofSeconds(5));
        assertThat(created.getFirst().closed()).isFalse();
    }

    private KafkaEventConsumer buildConsumer(
            Supplier<Consumer<byte[], byte[]>> clients, IEventHandler handler, ConsumerRecoveryConfig recovery) {
        EventConsumerConfig config = EventConsumerConfig.builder()
                .name("kagi-tenants")
                .topics(List.of(TOPIC))
                .maxAttempts(2)
                .initialBackoff(Duration.ofMillis(1))
                .build();
        EventProcessor processor = new EventProcessor(
                config, deduper, handler, producer, new EventTenantService(id -> TENANT), Clock.systemUTC());
        return new KafkaEventConsumer(config.name(), config.topics(), clients, processor, recovery, true);
    }

    @SafeVarargs
    private Supplier<Consumer<byte[], byte[]>> sequence(Supplier<MockConsumer<byte[], byte[]>>... clients) {
        Iterator<Supplier<MockConsumer<byte[], byte[]>>> next = List.of(clients).iterator();
        return () -> {
            MockConsumer<byte[], byte[]> client = next.next().get();
            created.add(client);
            return client;
        };
    }

    private static MockConsumer<byte[], byte[]> assign(MockConsumer<byte[], byte[]> client, long endOffset) {
        client.schedulePollTask(() -> {
            client.rebalance(List.of(PARTITION));
            client.updateBeginningOffsets(Map.of(PARTITION, 0L));
            client.updateEndOffsets(Map.of(PARTITION, endOffset));
        });
        return client;
    }

    private static MockConsumer<byte[], byte[]> stuckClient(long endOffset) {
        return assign(
                new MockConsumer<>("earliest") {
                    @Override
                    public synchronized ConsumerRecords<byte[], byte[]> poll(Duration timeout) {
                        super.poll(timeout);
                        return ConsumerRecords.empty();
                    }
                },
                endOffset);
    }

    private static MockConsumer<byte[], byte[]> workingClient(List<ConsumerRecord<byte[], byte[]>> records) {
        MockConsumer<byte[], byte[]> client = new MockConsumer<>("earliest");
        long end = records.stream().mapToLong(ConsumerRecord::offset).max().orElse(-1) + 1;
        assign(client, end);
        client.schedulePollTask(() -> records.forEach(client::addRecord));
        return client;
    }

    private static MockConsumer<byte[], byte[]> workingThenFailingClient(ConsumerRecord<byte[], byte[]> record) {
        MockConsumer<byte[], byte[]> client = workingClient(List.of(record));
        client.schedulePollTask(() -> {});
        client.schedulePollTask(() -> client.setPollException(new KafkaException("broker connection lost")));
        return client;
    }

    private static MockConsumer<byte[], byte[]> failingClient() {
        MockConsumer<byte[], byte[]> client = new MockConsumer<>("earliest");
        client.setPollException(new KafkaException("broker connection lost"));
        return client;
    }

    private MockConsumer<byte[], byte[]> failingClientThatNeverCloses() {
        MockConsumer<byte[], byte[]> client = new MockConsumer<>("earliest") {
            @Override
            public void close(CloseOptions option) {
                try {
                    release.await();
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                }
            }
        };
        client.setPollException(new KafkaException("broker connection lost"));
        return client;
    }

    private static long committedOffset(MockConsumer<byte[], byte[]> client) {
        Map<TopicPartition, OffsetAndMetadata> committed = client.committed(Set.of(PARTITION));
        OffsetAndMetadata offset = committed.get(PARTITION);
        return offset == null ? -1 : offset.offset();
    }

    private static ConsumerRecord<byte[], byte[]> buildRecord(long offset) {
        OutboxMessage message = OutboxMessage.builder()
                .id(UUID.randomUUID())
                .tenantId(TENANT.id())
                .aggregateType("tenant")
                .aggregateId("t")
                .aggregateVersion(offset + 1)
                .eventType("hashira.tenant.suspended.v1")
                .topic(TOPIC)
                .payload(("r" + offset).getBytes(StandardCharsets.UTF_8))
                .createdAt(Instant.now())
                .build();
        ProducerRecord<byte[], byte[]> produced =
                CloudEventRecordMapper.toProducerRecord("kumi/control-hashira", message);
        return new ConsumerRecord<>(
                TOPIC,
                0,
                offset,
                0L,
                TimestampType.CREATE_TIME,
                produced.key().length,
                produced.value().length,
                produced.key(),
                produced.value(),
                produced.headers(),
                Optional.empty());
    }

    private static void waitFor(String what, BooleanSupplier condition) {
        long deadline = System.nanoTime() + Duration.ofSeconds(10).toNanos();
        while (!condition.getAsBoolean()) {
            if (System.nanoTime() > deadline) {
                throw new AssertionError("timed out waiting for " + what);
            }
            try {
                Thread.sleep(20);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new AssertionError(e);
            }
        }
    }
}
