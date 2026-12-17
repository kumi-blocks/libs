package tech.kumi.testkit.auth;

import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Properties;
import java.util.UUID;
import java.util.concurrent.ExecutionException;
import org.apache.kafka.clients.producer.KafkaProducer;
import org.apache.kafka.clients.producer.ProducerConfig;
import org.apache.kafka.clients.producer.ProducerRecord;
import org.apache.kafka.common.serialization.ByteArraySerializer;
import tools.jackson.databind.json.JsonMapper;

public abstract class TestAccessRevocation {

    public static final String EVENT_TYPE = "kagi.access.revoked.v1";
    public static final String TOPIC = "kagi.access.v1";

    private static final JsonMapper MAPPER = JsonMapper.builder().build();

    private TestAccessRevocation() {}

    public static ProducerRecord<byte[], byte[]> buildRecord(
            String tenantId, String subject, String clientId, Instant notBefore) {
        Map<String, Object> payload = new LinkedHashMap<>();
        payload.put("tenant_id", tenantId);
        if (subject != null) {
            payload.put("subject", subject);
        }
        if (clientId != null) {
            payload.put("client_id", clientId);
        }
        payload.put("not_before", notBefore.toString());
        ProducerRecord<byte[], byte[]> record = new ProducerRecord<>(
                TOPIC, tenantId.getBytes(StandardCharsets.UTF_8), MAPPER.writeValueAsBytes(payload));
        addHeader(record, "ce_specversion", "1.0");
        addHeader(record, "ce_id", UUID.randomUUID().toString());
        addHeader(record, "ce_source", "kumi/kagi");
        addHeader(record, "ce_type", EVENT_TYPE);
        addHeader(record, "ce_time", Instant.now().toString());
        addHeader(record, "ce_tenantid", tenantId);
        addHeader(record, "content-type", "application/json");
        return record;
    }

    public static void publishRevocation(
            String bootstrapServers, String tenantId, String subject, String clientId, Instant notBefore) {
        Properties config = new Properties();
        config.put(ProducerConfig.BOOTSTRAP_SERVERS_CONFIG, bootstrapServers);
        config.put(ProducerConfig.KEY_SERIALIZER_CLASS_CONFIG, ByteArraySerializer.class);
        config.put(ProducerConfig.VALUE_SERIALIZER_CLASS_CONFIG, ByteArraySerializer.class);
        try (KafkaProducer<byte[], byte[]> producer = new KafkaProducer<>(config)) {
            producer.send(buildRecord(tenantId, subject, clientId, notBefore)).get();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IllegalStateException("publish access revocation", e);
        } catch (ExecutionException e) {
            throw new IllegalStateException("publish access revocation", e);
        }
    }

    private static void addHeader(ProducerRecord<byte[], byte[]> record, String key, String value) {
        record.headers().add(key, value.getBytes(StandardCharsets.UTF_8));
    }
}
