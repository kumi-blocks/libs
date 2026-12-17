package tech.kumi.auth.integration.kafka;

import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.List;
import java.util.Properties;
import java.util.function.Supplier;
import lombok.extern.slf4j.Slf4j;
import org.apache.kafka.clients.consumer.Consumer;
import org.apache.kafka.clients.consumer.ConsumerConfig;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.apache.kafka.clients.consumer.KafkaConsumer;
import org.apache.kafka.common.PartitionInfo;
import org.apache.kafka.common.TopicPartition;
import org.apache.kafka.common.errors.WakeupException;
import org.apache.kafka.common.header.Header;
import org.apache.kafka.common.serialization.ByteArrayDeserializer;
import org.springframework.context.SmartLifecycle;
import tech.kumi.auth.integration.jwks.IJwksClientPort;

@Slf4j
public class KeyRotationWatcher implements SmartLifecycle {

    public static final String EVENT_TYPE = "kagi.key.rotated";
    public static final String DEFAULT_TOPIC = "kagi.key.v1";

    private static final Duration POLL_TIMEOUT = Duration.ofMillis(500);
    private static final Duration PARTITION_REFRESH = Duration.ofSeconds(30);

    private final Supplier<Consumer<byte[], byte[]>> consumerFactory;
    private final String topic;
    private final IJwksClientPort keys;
    private volatile Consumer<byte[], byte[]> consumer;
    private volatile Thread thread;
    private volatile boolean running;

    public KeyRotationWatcher(String brokers, String topic, IJwksClientPort keys) {
        this(() -> createConsumer(brokers), topic, keys);
    }

    public KeyRotationWatcher(Supplier<Consumer<byte[], byte[]>> consumerFactory, String topic, IJwksClientPort keys) {
        this.consumerFactory = consumerFactory;
        this.topic = topic == null || topic.isBlank() ? DEFAULT_TOPIC : topic;
        this.keys = keys;
    }

    public static boolean isKeyRotated(String eventType) {
        return eventType != null && (eventType.equals(EVENT_TYPE) || eventType.startsWith(EVENT_TYPE + ".v"));
    }

    @Override
    public synchronized void start() {
        consumer = consumerFactory.get();
        running = true;
        thread = Thread.ofVirtual().name("jwks-rotation-watcher").start(this::runLoop);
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
        if (!isKeyRotated(type)) {
            return;
        }
        keys.invalidate();
        log.info(
                "[c=KeyRotationWatcher][m=handleRecord] JWKS cache invalidated - eventId={}, tenantId={}",
                readHeader(record, "ce_id"),
                readHeader(record, "ce_tenantid"));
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
            log.info("[c=KeyRotationWatcher][m=runLoop] Watcher stopped - topic={}", topic);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        } catch (RuntimeException e) {
            log.error("[c=KeyRotationWatcher][m=runLoop] Watcher failed - topic={}", topic, e);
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
        active.seekToEnd(added);
        added.forEach(active::position);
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
        config.put(ConsumerConfig.CLIENT_ID_CONFIG, "jwks-rotation-watcher");
        return new KafkaConsumer<>(config);
    }
}
