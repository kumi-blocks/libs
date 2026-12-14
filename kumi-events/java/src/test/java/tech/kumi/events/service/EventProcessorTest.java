package tech.kumi.events.service;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.nio.charset.StandardCharsets;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.apache.kafka.clients.producer.MockProducer;
import org.apache.kafka.clients.producer.ProducerRecord;
import org.apache.kafka.common.header.Header;
import org.apache.kafka.common.serialization.ByteArraySerializer;
import org.junit.jupiter.api.Test;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;
import tech.kumi.events.entity.EventConsumerConfig;
import tech.kumi.events.exception.PermanentEventException;
import tech.kumi.events.mapper.CloudEventRecordMapper;
import tech.kumi.store.entity.OutboxMessage;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;
import tech.kumi.tenancy.service.EventTenantService;

class EventProcessorTest {

    private static final Tenant TENANT = new Tenant(UUID.randomUUID(), "acme");
    private static final Clock CLOCK = Clock.fixed(Instant.parse("2026-12-14T08:00:00.5Z"), ZoneOffset.UTC);

    private final MockProducer<byte[], byte[]> producer =
            new MockProducer<>(true, null, new ByteArraySerializer(), new ByteArraySerializer());
    private final EventTenantService tenants = new EventTenantService(id -> {
        if (!id.equals(TENANT.id())) {
            throw new KumiException(ErrorCode.TENANT_NOT_RESOLVED, "unknown tenant");
        }
        return TENANT;
    });
    private final Map<UUID, Boolean> processed = new HashMap<>();
    private final IEventDeduper deduper = (consumer, eventId, effect) -> {
        if (processed.containsKey(eventId)) {
            return true;
        }
        effect.run();
        processed.put(eventId, true);
        return false;
    };
    private final List<String> calls = new ArrayList<>();

    private EventProcessor buildProcessor(IEventHandler handler) {
        EventConsumerConfig config = EventConsumerConfig.builder()
                .name("projector")
                .topics(List.of("kura.accounts"))
                .maxAttempts(3)
                .initialBackoff(Duration.ofMillis(1))
                .build();
        return new EventProcessor(config, deduper, handler, producer, tenants, CLOCK);
    }

    private static ConsumerRecord<byte[], byte[]> buildRecord(UUID tenantId) {
        OutboxMessage message = OutboxMessage.builder()
                .id(UUID.randomUUID())
                .tenantId(tenantId)
                .aggregateType("account")
                .aggregateId("a")
                .aggregateVersion(1)
                .eventType("kura.account.created.v1")
                .topic("kura.accounts")
                .headers(Map.of("kumi_dlq_reason", "old"))
                .payload("a@1".getBytes(StandardCharsets.UTF_8))
                .createdAt(Instant.now())
                .build();
        ProducerRecord<byte[], byte[]> produced = CloudEventRecordMapper.toProducerRecord("kumi/core-kura", message);
        ConsumerRecord<byte[], byte[]> record =
                new ConsumerRecord<>("kura.accounts", 2, 41, produced.key(), produced.value());
        produced.headers().forEach(header -> record.headers().add(header));
        return record;
    }

    private static Map<String, String> readHeaders(ProducerRecord<byte[], byte[]> record) {
        Map<String, String> headers = new HashMap<>();
        for (Header header : record.headers()) {
            headers.put(header.key(), new String(header.value(), StandardCharsets.UTF_8));
        }
        return headers;
    }

    @Test
    void handlerRunsWithTheTenantOfTheEventAndDuplicatesAreSkipped() {
        EventProcessor processor =
                buildProcessor(event -> calls.add(TenantContext.requireTenant().schema() + " " + event.type()));
        ConsumerRecord<byte[], byte[]> record = buildRecord(TENANT.id());

        assertThat(processor.processRecord(record)).isTrue();
        assertThat(processor.processRecord(record)).isTrue();

        assertThat(calls).containsExactly("acme kura.account.created.v1");
        assertThat(producer.history()).isEmpty();
        assertThat(TenantContext.findTenant()).isEmpty();
    }

    @Test
    void transientFailureIsRetried() {
        EventProcessor processor = buildProcessor(event -> {
            calls.add("attempt");
            if (calls.size() < 3) {
                throw new IllegalStateException("database busy");
            }
        });

        assertThat(processor.processRecord(buildRecord(TENANT.id()))).isTrue();
        assertThat(calls).hasSize(3);
        assertThat(producer.history()).isEmpty();
    }

    @Test
    void persistentFailureGoesToTheDeadLetterTopicWithItsHeaders() {
        EventProcessor processor = buildProcessor(event -> {
            calls.add("attempt");
            throw new IllegalStateException("projection rejected");
        });
        ConsumerRecord<byte[], byte[]> record = buildRecord(TENANT.id());

        assertThat(processor.processRecord(record)).isTrue();

        assertThat(calls).hasSize(3);
        ProducerRecord<byte[], byte[]> dead = producer.history().getFirst();
        assertThat(dead.topic()).isEqualTo("kura.accounts.dlq");
        assertThat(dead.key()).isEqualTo(record.key());
        assertThat(dead.value()).isEqualTo(record.value());
        assertThat(readHeaders(dead))
                .containsEntry("kumi_dlq_reason", "projection rejected")
                .containsEntry("kumi_dlq_attempts", "3")
                .containsEntry("kumi_dlq_consumer", "projector")
                .containsEntry("kumi_dlq_topic", "kura.accounts")
                .containsEntry("kumi_dlq_partition", "2")
                .containsEntry("kumi_dlq_offset", "41")
                .containsEntry("kumi_dlq_time", "2026-12-14T08:00:00.5Z")
                .containsEntry("ce_tenantid", TENANT.id().toString());
        assertThat(dead.headers().headers("kumi_dlq_reason")).hasSize(1);
    }

    @Test
    void permanentFailureSkipsTheRetries() {
        EventProcessor processor = buildProcessor(event -> {
            calls.add("attempt");
            throw new PermanentEventException(new IllegalArgumentException("bad payload"));
        });

        assertThat(processor.processRecord(buildRecord(TENANT.id()))).isTrue();

        assertThat(calls).hasSize(1);
        assertThat(readHeaders(producer.history().getFirst()))
                .containsEntry("kumi_dlq_reason", "bad payload")
                .containsEntry("kumi_dlq_attempts", "1");
    }

    @Test
    void unknownTenantAndInvalidRecordGoStraightToTheDeadLetterTopic() {
        EventProcessor processor = buildProcessor(event -> calls.add("handled"));
        ConsumerRecord<byte[], byte[]> invalid = new ConsumerRecord<>("kura.accounts", 0, 0, null, new byte[0]);

        assertThat(processor.processRecord(buildRecord(UUID.randomUUID()))).isTrue();
        assertThat(processor.processRecord(invalid)).isTrue();

        assertThat(calls).isEmpty();
        assertThat(producer.history())
                .extracting(record -> readHeaders(record).get("kumi_dlq_attempts"))
                .containsExactly("1", "0");
        assertThat(readHeaders(producer.history().getFirst()).get("kumi_dlq_reason"))
                .contains("KUMI-0013");
    }

    @Test
    void stoppingProcessorNeitherRetriesNorCommits() {
        EventProcessor[] holder = new EventProcessor[1];
        holder[0] = buildProcessor(event -> {
            holder[0].requestStop();
            throw new IllegalStateException("shutting down");
        });

        assertThat(holder[0].processRecord(buildRecord(TENANT.id()))).isFalse();
        assertThat(holder[0].isStopping()).isTrue();
        assertThat(producer.history()).isEmpty();
    }

    @Test
    void backoffDoublesUpToTheMaximum() {
        EventConsumerConfig config =
                EventConsumerConfig.builder().name("c").topics(List.of("t")).build();
        EventProcessor processor = new EventProcessor(config, deduper, event -> {}, producer, tenants, CLOCK);

        assertThat(config.maxAttempts()).isEqualTo(5);
        assertThat(processor.computeBackoff(1)).isEqualTo(Duration.ofMillis(100));
        assertThat(processor.computeBackoff(3)).isEqualTo(Duration.ofMillis(400));
        assertThat(processor.computeBackoff(20)).isEqualTo(Duration.ofSeconds(5));
    }

    @Test
    void longReasonIsCutAtAValidUtf8Boundary() {
        String reason = "é".repeat(1500);

        String truncated = EventProcessor.truncateReason(reason);

        assertThat(truncated.getBytes(StandardCharsets.UTF_8)).hasSizeLessThanOrEqualTo(2048);
        assertThat(truncated).hasSize(1024);
        assertThat(EventProcessor.truncateReason("short")).isEqualTo("short");
    }

    @Test
    void consumerConfigRequiresNameAndTopics() {
        assertThatThrownBy(() -> EventConsumerConfig.builder().name("c").build())
                .isInstanceOf(IllegalArgumentException.class);
    }
}
