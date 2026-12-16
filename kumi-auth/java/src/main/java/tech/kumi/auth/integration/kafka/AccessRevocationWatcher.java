package tech.kumi.auth.integration.kafka;

import java.nio.charset.StandardCharsets;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Properties;
import java.util.UUID;
import java.util.function.Function;
import java.util.function.Supplier;
import java.util.stream.Collectors;
import lombok.extern.slf4j.Slf4j;
import org.apache.kafka.clients.consumer.Consumer;
import org.apache.kafka.clients.consumer.ConsumerConfig;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.apache.kafka.clients.consumer.KafkaConsumer;
import org.apache.kafka.clients.consumer.OffsetAndTimestamp;
import org.apache.kafka.common.PartitionInfo;
import org.apache.kafka.common.TopicPartition;
import org.apache.kafka.common.errors.WakeupException;
import org.apache.kafka.common.header.Header;
import org.apache.kafka.common.serialization.ByteArrayDeserializer;
import org.springframework.context.SmartLifecycle;
import tech.kumi.auth.entity.Revocation;
import tech.kumi.auth.service.RevocationRegistry;
import tech.kumi.tenancy.service.TenantClaimService;
import tools.jackson.databind.JsonNode;
import tools.jackson.databind.json.JsonMapper;

@Slf4j
public class AccessRevocationWatcher implements SmartLifecycle {

    public static final String EVENT_TYPE = "kagi.access.revoked";
    public static final String DEFAULT_TOPIC = "kagi.access.v1";

    private static final Duration POLL_TIMEOUT = Duration.ofMillis(500);
    private static final Duration PARTITION_REFRESH = Duration.ofSeconds(30);
    private static final JsonMapper MAPPER = JsonMapper.builder().build();

    private final Supplier<Consumer<byte[], byte[]>> consumerFactory;
    private final String topic;
    private final RevocationRegistry revocations;
    private final Duration lookback;
    private final Clock clock;
    private volatile Consumer<byte[], byte[]> consumer;
    private volatile Thread thread;
    private volatile boolean running;
    private volatile long since;

    public AccessRevocationWatcher(
            String brokers, String topic, RevocationRegistry revocations, Duration lookback, Clock clock) {
        this(() -> createConsumer(brokers), topic, revocations, lookback, clock);
    }

    public AccessRevocationWatcher(
            Supplier<Consumer<byte[], byte[]>> consumerFactory,
            String topic,
            RevocationRegistry revocations,
            Duration lookback,
            Clock clock) {
        this.consumerFactory = consumerFactory;
        this.topic = topic == null || topic.isBlank() ? DEFAULT_TOPIC : topic;
        this.revocations = revocations;
        this.lookback = lookback == null || !lookback.isPositive() ? RevocationRegistry.DEFAULT_LOOKBACK : lookback;
        this.clock = clock;
    }

    public static boolean isAccessRevoked(String eventType) {
        return eventType != null && (eventType.equals(EVENT_TYPE) || eventType.startsWith(EVENT_TYPE + ".v"));
    }

    public static Optional<Revocation> parseRevocation(byte[] payload, String eventTenantId) {
        try {
            JsonNode body = MAPPER.readTree(payload);
            Optional<UUID> tenantId =
                    TenantClaimService.parseTenantId(body.path("tenant_id").asString(""));
            Optional<UUID> eventTenant = TenantClaimService.parseTenantId(eventTenantId);
            if (tenantId.isEmpty() || (eventTenant.isPresent() && !eventTenant.equals(tenantId))) {
                return Optional.empty();
            }
            Instant notBefore = Instant.parse(body.path("not_before").asString(""));
            return Optional.of(new Revocation(
                    tenantId.get(),
                    body.path("subject").asString(""),
                    body.path("client_id").asString(""),
                    notBefore));
        } catch (RuntimeException e) {
            return Optional.empty();
        }
    }

    @Override
    public synchronized void start() {
        since = clock.instant().minus(lookback).toEpochMilli();
        consumer = consumerFactory.get();
        running = true;
        thread = Thread.ofVirtual().name("access-revocation-watcher").start(this::runLoop);
    }

    @Override
    public synchronized void stop() {
        running = false;
        if (consumer != null) {
            consumer.wakeup();
        }
        if (thread != null) {
            try {
                thread.join(Duration.ofSeconds(5));
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        }
    }

    @Override
    public boolean isRunning() {
        return running;
    }

    public void handleRecord(ConsumerRecord<byte[], byte[]> record) {
        String type = readHeader(record, "ce_type");
        if (!isAccessRevoked(type)) {
            return;
        }
        String eventId = readHeader(record, "ce_id");
        Optional<Revocation> revocation = parseRevocation(
                record.value() == null ? new byte[0] : record.value(), readHeader(record, "ce_tenantid"));
        if (revocation.isEmpty()) {
            log.warn(
                    "[c=AccessRevocationWatcher][m=handleRecord] Invalid access revocation skipped - eventId={}, offset={}",
                    eventId,
                    record.offset());
            return;
        }
        revocations.record(revocation.get());
        log.info(
                "[c=AccessRevocationWatcher][m=handleRecord] Access revoked - eventId={}, tenantId={}, subject={}, clientId={}, notBefore={}",
                eventId,
                revocation.get().tenantId(),
                revocation.get().subject(),
                revocation.get().clientId(),
                revocation.get().notBefore());
    }

    private void runLoop() {
        long nextRefresh = 0;
        try (Consumer<byte[], byte[]> active = consumer) {
            while (running) {
                if (System.nanoTime() >= nextRefresh) {
                    assignPartitions(active);
                    nextRefresh = System.nanoTime() + PARTITION_REFRESH.toNanos();
                }
                if (active.assignment().isEmpty()) {
                    Thread.sleep(POLL_TIMEOUT);
                    continue;
                }
                active.poll(POLL_TIMEOUT).forEach(this::handleRecord);
            }
        } catch (WakeupException e) {
            log.info("[c=AccessRevocationWatcher][m=runLoop] Watcher stopped - topic={}", topic);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        } catch (RuntimeException e) {
            log.error("[c=AccessRevocationWatcher][m=runLoop] Watcher failed - topic={}", topic, e);
        } finally {
            running = false;
        }
    }

    private void assignPartitions(Consumer<byte[], byte[]> active) {
        List<PartitionInfo> partitions = active.partitionsFor(topic);
        if (partitions == null || partitions.size() == active.assignment().size()) {
            return;
        }
        List<TopicPartition> assigned = partitions.stream()
                .map(info -> new TopicPartition(info.topic(), info.partition()))
                .toList();
        List<TopicPartition> added =
                assigned.stream().filter(p -> !active.assignment().contains(p)).toList();
        active.assign(assigned);
        Map<TopicPartition, OffsetAndTimestamp> offsets =
                active.offsetsForTimes(added.stream().collect(Collectors.toMap(Function.identity(), p -> since)));
        for (TopicPartition partition : added) {
            OffsetAndTimestamp offset = offsets.get(partition);
            if (offset == null) {
                active.seekToEnd(List.of(partition));
            } else {
                active.seek(partition, offset.offset());
            }
            active.position(partition);
        }
    }

    private static String readHeader(ConsumerRecord<byte[], byte[]> record, String name) {
        Header header = record.headers().lastHeader(name);
        return header == null ? null : new String(header.value(), StandardCharsets.UTF_8);
    }

    private static Consumer<byte[], byte[]> createConsumer(String brokers) {
        Properties config = new Properties();
        config.put(ConsumerConfig.BOOTSTRAP_SERVERS_CONFIG, brokers);
        config.put(ConsumerConfig.ENABLE_AUTO_COMMIT_CONFIG, false);
        config.put(ConsumerConfig.KEY_DESERIALIZER_CLASS_CONFIG, ByteArrayDeserializer.class);
        config.put(ConsumerConfig.VALUE_DESERIALIZER_CLASS_CONFIG, ByteArrayDeserializer.class);
        config.put(ConsumerConfig.CLIENT_ID_CONFIG, "access-revocation-watcher");
        return new KafkaConsumer<>(config);
    }
}
