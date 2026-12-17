package tech.kumi.events.service;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.apache.kafka.clients.producer.MockProducer;
import org.apache.kafka.clients.producer.Producer;
import org.apache.kafka.clients.producer.ProducerRecord;
import org.apache.kafka.clients.producer.RecordMetadata;
import org.apache.kafka.common.header.Header;
import org.apache.kafka.common.serialization.ByteArraySerializer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import tech.kumi.events.entity.RelayBatchResult;
import tech.kumi.events.exception.OutboxPublishException;
import tech.kumi.events.mapper.CloudEventRecordMapper;
import tech.kumi.events.support.EventsFixture;
import tech.kumi.events.support.PostgresTestDatabase;
import tech.kumi.store.entity.OutboxMessage;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;

class OutboxRelayIntegrationTest extends EventsFixture {

    private final Producer<byte[], byte[]> producer = BROKER.createProducer();

    @AfterEach
    void closeProducer() {
        producer.close();
    }

    private OutboxRelayService buildRelay(Producer<byte[], byte[]> target, int batchSize) {
        return new OutboxRelayService(
                transactions, outbox, lockRepository, target, SOURCE, batchSize, Duration.ofSeconds(10));
    }

    @Test
    void outboxIsRelayedPerTenantWithExactHeadersKeyAndOrder() {
        String topic = "kumi.it.keys";
        BROKER.createTopic(topic, 6);
        Tenant one = PostgresTestDatabase.newTenant(PostgresTestDatabase.SCHEMA_ONE);
        Tenant two = PostgresTestDatabase.newTenant(PostgresTestDatabase.SCHEMA_TWO);
        for (long version = 1; version <= 3; version++) {
            for (String aggregate : List.of("a", "b", "c")) {
                writeOutbox(one, buildMessage(topic, aggregate, version));
            }
        }
        OutboxMessage traced = buildMessage(topic, "a", 1).toBuilder()
                .headers(Map.of("traceparent", "00-0102030000000000000000000000000-0405060000000000-01"))
                .build();
        writeOutbox(two, traced);

        buildRelay(producer, 4).relayPending(one);
        assertThat(countPending(one, topic)).isZero();
        assertThat(countPending(two, topic)).isEqualTo(1);
        buildRelay(producer, 4).relayPending(two);

        Map<String, List<String>> byKey = new HashMap<>();
        Map<String, Set<Integer>> partitions = new HashMap<>();
        ConsumerRecord<byte[], byte[]> twoRecord = null;
        for (ConsumerRecord<byte[], byte[]> record : BROKER.readRecords(topic, 10)) {
            String key = new String(record.key(), StandardCharsets.UTF_8);
            byKey.computeIfAbsent(key, ignored -> new ArrayList<>())
                    .add(new String(record.value(), StandardCharsets.UTF_8));
            partitions.computeIfAbsent(key, ignored -> new HashSet<>()).add(record.partition());
            if (key.equals(two.id() + ":a")) {
                twoRecord = record;
            }
        }
        for (String aggregate : List.of("a", "b", "c")) {
            String key = one.id() + ":" + aggregate;
            assertThat(byKey.get(key)).containsExactly(aggregate + "@1", aggregate + "@2", aggregate + "@3");
            assertThat(partitions.get(key)).hasSize(1);
        }
        assertThat(twoRecord).isNotNull();
        List<String> headerKeys = new ArrayList<>();
        Map<String, String> headers = new HashMap<>();
        for (Header header : twoRecord.headers()) {
            headerKeys.add(header.key());
            headers.put(header.key(), new String(header.value(), StandardCharsets.UTF_8));
        }
        assertThat(headerKeys)
                .containsExactly(
                        "ce_aggregatetype",
                        "ce_aggregateversion",
                        "ce_id",
                        "ce_source",
                        "ce_specversion",
                        "ce_subject",
                        "ce_tenantid",
                        "ce_time",
                        "ce_type",
                        "content-type",
                        "traceparent");
        assertThat(headers)
                .containsEntry("ce_source", SOURCE)
                .containsEntry("ce_type", "kura.account.changed.v1")
                .containsEntry("ce_subject", "a")
                .containsEntry("ce_tenantid", two.id().toString())
                .containsEntry("ce_aggregateversion", "1")
                .containsEntry("ce_specversion", "1.0")
                .containsEntry("traceparent", "00-0102030000000000000000000000000-0405060000000000-01");
        assertThat(headers.get("ce_time")).matches("\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}(\\.\\d{1,9})?Z");
    }

    @Test
    void onlyOneReplicaRelaysAnOutboxAtATime() {
        String topic = "kumi.it.replicas";
        Tenant one = PostgresTestDatabase.newTenant(PostgresTestDatabase.SCHEMA_ONE);
        writeOutbox(one, buildMessage(topic, "a", 1));
        MockProducer<byte[], byte[]> mock =
                new MockProducer<>(true, null, new ByteArraySerializer(), new ByteArraySerializer());
        OutboxRelayService relay = buildRelay(mock, 10);

        RelayBatchResult blocked = TenantContext.callWithTenant(
                one,
                () -> transactions.callInTransaction(() -> {
                    assertThat(lockRepository.tryLockOutbox()).isTrue();
                    return relay.relayBatch(one);
                }));

        assertThat(blocked.fetched()).isZero();
        assertThat(mock.history()).isEmpty();
        relay.relayPending(one);
        assertThat(mock.history()).extracting(ProducerRecord::topic).contains(topic);
    }

    @Test
    void failedPublishIsMarkedAndHoldsTheLaterMessagesOfItsKey() {
        String topic = "kumi.it.failures";
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);
        writeOutbox(tenant, buildMessage(topic, "a", 1), buildMessage(topic, "a", 2), buildMessage(topic, "b", 1));
        FailingProducer failing = new FailingProducer(tenant.id() + ":a");
        OutboxRelayService relay = buildRelay(failing, 10);

        assertThatThrownBy(() -> relay.relayPending(tenant))
                .isInstanceOf(OutboxPublishException.class)
                .hasMessageContaining("broker rejected");

        assertThat(failing.history())
                .extracting(record -> new String(record.value(), StandardCharsets.UTF_8))
                .containsExactly("b@1");
        List<Map<String, Object>> pending = TenantContext.callWithTenant(
                tenant,
                () -> transactions.callInTransaction(() ->
                        jdbc.queryForList("SELECT aggregate_id, aggregate_version, attempts, last_error FROM outbox "
                                + "WHERE published_at IS NULL ORDER BY aggregate_id, aggregate_version")));
        assertThat(pending).hasSize(2);
        assertThat(pending.get(0))
                .containsEntry("aggregate_id", "a")
                .containsEntry("attempts", 1)
                .containsEntry("last_error", "broker rejected");
        assertThat(pending.get(1)).containsEntry("aggregate_id", "a").containsEntry("attempts", 0);
    }

    @Test
    void drainTimeoutOnShutdownReturnsTheBatchToPendingWithoutMarkingIt() throws InterruptedException {
        String topic = "kumi.it.drain";
        Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SCHEMA_TWO);
        CountDownLatch sending = new CountDownLatch(1);
        MockProducer<byte[], byte[]> hanging =
                new MockProducer<>(false, null, new ByteArraySerializer(), new ByteArraySerializer()) {
                    @Override
                    public synchronized Future<RecordMetadata> send(ProducerRecord<byte[], byte[]> record) {
                        sending.countDown();
                        return new CompletableFuture<>();
                    }
                };
        OutboxRelayWorker worker = new OutboxRelayWorker(
                buildRelay(hanging, 10), () -> List.of(tenant), Duration.ofMillis(50), Duration.ofMillis(200), true);
        writeOutbox(tenant, buildMessage(topic, "a", 1));

        worker.start();
        assertThat(sending.await(10, TimeUnit.SECONDS)).isTrue();
        worker.stop();

        List<Map<String, Object>> pending = TenantContext.callWithTenant(
                tenant,
                () -> transactions.callInTransaction(() -> jdbc.queryForList(
                        "SELECT attempts FROM outbox WHERE topic = ? AND published_at IS NULL", topic)));
        assertThat(pending).singleElement().satisfies(row -> assertThat(row).containsEntry("attempts", 0));
    }

    @Test
    void relayRequiresASource() {
        assertThatThrownBy(() -> new OutboxRelayService(transactions, outbox, lockRepository, producer, "", 0, null))
                .isInstanceOf(IllegalArgumentException.class);
        assertThat(CloudEventRecordMapper.buildPartitionKey(new UUID(0, 1), "x"))
                .isEqualTo("00000000-0000-0000-0000-000000000001:x");
    }

    private static final class FailingProducer extends MockProducer<byte[], byte[]> {

        private final String failingKey;

        private FailingProducer(String failingKey) {
            super(true, null, new ByteArraySerializer(), new ByteArraySerializer());
            this.failingKey = failingKey;
        }

        @Override
        public synchronized Future<RecordMetadata> send(ProducerRecord<byte[], byte[]> record) {
            if (new String(record.key(), StandardCharsets.UTF_8).equals(failingKey)) {
                return CompletableFuture.failedFuture(new IllegalStateException("broker rejected"));
            }
            return super.send(record);
        }
    }
}
