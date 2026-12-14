package tech.kumi.events.mapper;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.time.OffsetDateTime;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.apache.kafka.clients.producer.ProducerRecord;
import org.apache.kafka.common.header.Header;
import org.apache.kafka.common.header.internals.RecordHeaders;
import org.junit.jupiter.api.DynamicTest;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.TestFactory;
import tech.kumi.events.entity.CloudEvent;
import tech.kumi.events.exception.InvalidCloudEventException;
import tech.kumi.events.support.ConformanceFile;
import tech.kumi.store.entity.OutboxMessage;

class CloudEventConformanceTest {

    private static final ConformanceFile SUITE = ConformanceFile.read("record.yaml");

    @TestFactory
    List<DynamicTest> messagesBecomeTheSameRecordsAsInGo() {
        return SUITE.readCases("build").stream()
                .map(c -> DynamicTest.dynamicTest((String) c.get("name"), () -> {
                    ProducerRecord<byte[], byte[]> record = CloudEventRecordMapper.toProducerRecord(
                            (String) c.get("source"), toMessage(readMap(c, "message")));
                    Map<String, Object> expected = readMap(c, "record");
                    assertThat(record.topic()).isEqualTo(expected.get("topic"));
                    assertThat(new String(record.key(), StandardCharsets.UTF_8)).isEqualTo(expected.get("key"));
                    assertThat(new String(record.value(), StandardCharsets.UTF_8))
                            .isEqualTo(expected.get("value"));
                    List<List<String>> headers = new ArrayList<>();
                    for (Header header : record.headers()) {
                        headers.add(List.of(header.key(), new String(header.value(), StandardCharsets.UTF_8)));
                    }
                    assertThat(headers).isEqualTo(expected.get("headers"));
                }))
                .toList();
    }

    @TestFactory
    List<DynamicTest> incompleteMessagesAreRejected() {
        return SUITE.readCases("invalid").stream()
                .map(c -> DynamicTest.dynamicTest(
                        (String) c.get("name"),
                        () -> assertThatThrownBy(() -> CloudEventRecordMapper.toProducerRecord(
                                        (String) c.get("source"), toMessage(readMap(c, "message"))))
                                .isInstanceOf(InvalidCloudEventException.class)))
                .toList();
    }

    @TestFactory
    List<DynamicTest> recordsAreParsedLikeInGo() {
        return SUITE.readCases("parse").stream()
                .map(c -> DynamicTest.dynamicTest((String) c.get("name"), () -> {
                    RecordHeaders headers = new RecordHeaders();
                    readMap(c, "headers")
                            .forEach((key, value) ->
                                    headers.add(key, String.valueOf(value).getBytes(StandardCharsets.UTF_8)));
                    byte[] data = "data".getBytes(StandardCharsets.UTF_8);
                    Map<String, Object> expected = readMap(c, "event");
                    if (expected == null) {
                        assertThatThrownBy(() -> CloudEventRecordMapper.toCloudEvent(headers, data))
                                .isInstanceOf(InvalidCloudEventException.class);
                        return;
                    }
                    CloudEvent event = CloudEventRecordMapper.toCloudEvent(headers, data);
                    assertThat(event.id()).hasToString((String) expected.get("id"));
                    assertThat(event.source()).isEqualTo(expected.get("source"));
                    assertThat(event.type()).isEqualTo(expected.get("type"));
                    assertThat(event.subject()).isEqualTo(expected.get("subject"));
                    assertThat(event.time() == null ? "" : CloudEventRecordMapper.formatTime(event.time()))
                            .isEqualTo(expected.get("time"));
                    assertThat(event.tenantId()).hasToString((String) expected.get("tenant_id"));
                    assertThat(event.aggregateType()).isEqualTo(expected.get("aggregate_type"));
                    assertThat(event.aggregateVersion())
                            .isEqualTo(((Number) expected.get("aggregate_version")).longValue());
                    assertThat(event.dataContentType()).isEqualTo(expected.get("data_content_type"));
                    assertThat(event.data()).isEqualTo(data);
                }))
                .toList();
    }

    @Test
    void recordRoundTripsIntoTheSameEvent() {
        OutboxMessage message = toMessage(readMap(SUITE.readCases("build").getFirst(), "message"));
        ProducerRecord<byte[], byte[]> record = CloudEventRecordMapper.toProducerRecord("kumi/core-kura", message);

        CloudEvent event = CloudEventRecordMapper.toCloudEvent(record.headers(), record.value());

        assertThat(event.id()).isEqualTo(message.id());
        assertThat(event.tenantId()).isEqualTo(message.tenantId());
        assertThat(event.time()).isEqualTo(message.createdAt());
        assertThat(event.aggregateVersion()).isEqualTo(7);
    }

    @SuppressWarnings("unchecked")
    private static Map<String, Object> readMap(Map<String, Object> source, String key) {
        return (Map<String, Object>) source.get(key);
    }

    @SuppressWarnings("unchecked")
    private static OutboxMessage toMessage(Map<String, Object> m) {
        return OutboxMessage.builder()
                .id(UUID.fromString((String) m.get("id")))
                .tenantId(UUID.fromString((String) m.get("tenant_id")))
                .aggregateType((String) m.get("aggregate_type"))
                .aggregateId((String) m.get("aggregate_id"))
                .aggregateVersion(((Number) m.get("aggregate_version")).longValue())
                .eventType((String) m.get("event_type"))
                .topic((String) m.get("topic"))
                .headers((Map<String, String>) m.get("headers"))
                .payload(((String) m.get("payload")).getBytes(StandardCharsets.UTF_8))
                .createdAt(parseTime((String) m.get("created_at")))
                .build();
    }

    private static Instant parseTime(String raw) {
        return OffsetDateTime.parse(raw).toInstant();
    }
}
