package tech.kumi.events.mapper;

import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.time.LocalDateTime;
import java.time.OffsetDateTime;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.time.format.DateTimeParseException;
import java.util.HashMap;
import java.util.Map;
import java.util.TreeMap;
import java.util.UUID;
import org.apache.kafka.clients.producer.ProducerRecord;
import org.apache.kafka.common.header.Header;
import org.apache.kafka.common.header.Headers;
import org.apache.kafka.common.header.internals.RecordHeaders;
import tech.kumi.events.entity.CloudEvent;
import tech.kumi.events.exception.InvalidCloudEventException;
import tech.kumi.store.entity.OutboxMessage;

public abstract class CloudEventRecordMapper {

    public static final String SPEC_VERSION = "1.0";
    public static final String DEFAULT_CONTENT_TYPE = "application/json";

    public static final String HEADER_CONTENT_TYPE = "content-type";
    public static final String HEADER_SPEC_VERSION = "ce_specversion";
    public static final String HEADER_ID = "ce_id";
    public static final String HEADER_SOURCE = "ce_source";
    public static final String HEADER_TYPE = "ce_type";
    public static final String HEADER_TIME = "ce_time";
    public static final String HEADER_SUBJECT = "ce_subject";
    public static final String HEADER_TENANT_ID = "ce_tenantid";
    public static final String HEADER_AGGREGATE_TYPE = "ce_aggregatetype";
    public static final String HEADER_AGGREGATE_VERSION = "ce_aggregateversion";

    private static final String ATTRIBUTE_PREFIX = "ce_";
    private static final UUID NIL = new UUID(0, 0);
    private static final DateTimeFormatter SECONDS = DateTimeFormatter.ofPattern("uuuu-MM-dd'T'HH:mm:ss");

    private CloudEventRecordMapper() {}

    public static String buildPartitionKey(UUID tenantId, String aggregateId) {
        return tenantId + ":" + aggregateId;
    }

    public static ProducerRecord<byte[], byte[]> toProducerRecord(String source, OutboxMessage message) {
        validateMessage(source, message);
        Map<String, String> headers = new TreeMap<>();
        headers.put(HEADER_CONTENT_TYPE, DEFAULT_CONTENT_TYPE);
        if (message.headers() != null) {
            message.headers().forEach((key, value) -> {
                if (!key.startsWith(ATTRIBUTE_PREFIX)) {
                    headers.put(key, value);
                }
            });
        }
        headers.put(HEADER_SPEC_VERSION, SPEC_VERSION);
        headers.put(HEADER_ID, message.id().toString());
        headers.put(HEADER_SOURCE, source);
        headers.put(HEADER_TYPE, message.eventType());
        headers.put(HEADER_TIME, formatTime(message.createdAt()));
        headers.put(HEADER_SUBJECT, message.aggregateId());
        headers.put(HEADER_TENANT_ID, message.tenantId().toString());
        headers.put(HEADER_AGGREGATE_TYPE, message.aggregateType() == null ? "" : message.aggregateType());
        headers.put(HEADER_AGGREGATE_VERSION, Long.toString(message.aggregateVersion()));

        RecordHeaders recordHeaders = new RecordHeaders();
        headers.forEach((key, value) -> recordHeaders.add(key, value.getBytes(StandardCharsets.UTF_8)));
        byte[] key =
                buildPartitionKey(message.tenantId(), message.aggregateId()).getBytes(StandardCharsets.UTF_8);
        return new ProducerRecord<>(message.topic(), null, key, message.payload(), recordHeaders);
    }

    public static CloudEvent toCloudEvent(Headers recordHeaders, byte[] value) {
        Map<String, String> headers = new HashMap<>();
        for (Header header : recordHeaders) {
            headers.put(header.key(), header.value() == null ? "" : new String(header.value(), StandardCharsets.UTF_8));
        }
        if (!SPEC_VERSION.equals(headers.get(HEADER_SPEC_VERSION))) {
            throw new InvalidCloudEventException("unsupported " + HEADER_SPEC_VERSION + " \""
                    + headers.getOrDefault(HEADER_SPEC_VERSION, "") + "\"");
        }
        for (String required : new String[] {HEADER_SOURCE, HEADER_TYPE}) {
            if (headers.getOrDefault(required, "").isEmpty()) {
                throw new InvalidCloudEventException("missing " + required);
            }
        }
        return new CloudEvent(
                parseUuidHeader(headers, HEADER_ID),
                headers.get(HEADER_SOURCE),
                headers.get(HEADER_TYPE),
                headers.getOrDefault(HEADER_SUBJECT, ""),
                parseTimeHeader(headers.getOrDefault(HEADER_TIME, "")),
                parseUuidHeader(headers, HEADER_TENANT_ID),
                headers.getOrDefault(HEADER_AGGREGATE_TYPE, ""),
                parseVersionHeader(headers.getOrDefault(HEADER_AGGREGATE_VERSION, "")),
                headers.getOrDefault(HEADER_CONTENT_TYPE, ""),
                value);
    }

    public static String formatTime(Instant time) {
        LocalDateTime utc = LocalDateTime.ofInstant(time, ZoneOffset.UTC);
        String formatted = SECONDS.format(utc);
        int nanos = utc.getNano();
        if (nanos == 0) {
            return formatted + "Z";
        }
        String fraction = String.format("%09d", nanos).replaceAll("0+$", "");
        return formatted + "." + fraction + "Z";
    }

    private static Instant parseTimeHeader(String raw) {
        if (raw.isEmpty()) {
            return null;
        }
        try {
            return OffsetDateTime.parse(raw, DateTimeFormatter.ISO_OFFSET_DATE_TIME)
                    .toInstant();
        } catch (DateTimeParseException e) {
            throw new InvalidCloudEventException(HEADER_TIME + ": " + e.getMessage());
        }
    }

    private static long parseVersionHeader(String raw) {
        if (raw.isEmpty()) {
            return 0;
        }
        try {
            return Long.parseLong(raw);
        } catch (NumberFormatException e) {
            throw new InvalidCloudEventException(HEADER_AGGREGATE_VERSION + ": " + e.getMessage());
        }
    }

    private static UUID parseUuidHeader(Map<String, String> headers, String key) {
        String raw = headers.getOrDefault(key, "");
        try {
            UUID id = UUID.fromString(raw);
            if (raw.length() == 36 && !NIL.equals(id)) {
                return id;
            }
        } catch (IllegalArgumentException ignored) {
        }
        throw new InvalidCloudEventException("invalid " + key + " \"" + raw + "\"");
    }

    private static void validateMessage(String source, OutboxMessage message) {
        if (source == null || source.isEmpty()) {
            throw new InvalidCloudEventException("empty source");
        }
        if (message.id() == null || NIL.equals(message.id())) {
            throw new InvalidCloudEventException("empty id");
        }
        if (message.tenantId() == null || NIL.equals(message.tenantId())) {
            throw new InvalidCloudEventException("empty tenant id");
        }
        if (isEmpty(message.aggregateId())) {
            throw new InvalidCloudEventException("empty aggregate id");
        }
        if (isEmpty(message.eventType())) {
            throw new InvalidCloudEventException("empty event type");
        }
        if (isEmpty(message.topic())) {
            throw new InvalidCloudEventException("empty topic");
        }
    }

    private static boolean isEmpty(String value) {
        return value == null || value.isEmpty();
    }
}
