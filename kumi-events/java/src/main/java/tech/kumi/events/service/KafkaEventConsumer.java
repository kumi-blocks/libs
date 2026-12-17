package tech.kumi.events.service;

import java.time.Duration;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.function.Supplier;
import lombok.extern.slf4j.Slf4j;
import org.apache.kafka.clients.consumer.CloseOptions;
import org.apache.kafka.clients.consumer.Consumer;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.apache.kafka.clients.consumer.ConsumerRecords;
import org.apache.kafka.clients.consumer.OffsetAndMetadata;
import org.apache.kafka.common.KafkaException;
import org.apache.kafka.common.TopicPartition;
import org.apache.kafka.common.errors.WakeupException;
import org.springframework.context.SmartLifecycle;
import tech.kumi.events.entity.ConsumerRecoveryConfig;

@Slf4j
public class KafkaEventConsumer implements SmartLifecycle {

    private static final Duration POLL_TIMEOUT = Duration.ofMillis(500);
    private static final Duration STOP_TIMEOUT = Duration.ofSeconds(30);
    private static final Duration OFFSETS_TIMEOUT = Duration.ofSeconds(5);
    private static final Duration CLOSE_GRACE = Duration.ofSeconds(2);
    private static final long UNKNOWN = -1;

    private final String name;
    private final List<String> topics;
    private final Supplier<Consumer<byte[], byte[]>> consumerSupplier;
    private final EventProcessor processor;
    private final ConsumerRecoveryConfig recovery;
    private final boolean autoStartup;

    private volatile boolean running;
    private volatile Consumer<byte[], byte[]> consumer;
    private CountDownLatch stopSignal = new CountDownLatch(0);
    private Thread thread;

    private Map<TopicPartition, Long> lastPositions = Map.of();
    private long lastProgressNanos;
    private long nextCheckNanos;
    private volatile int attempts;
    private volatile long recreations;

    public KafkaEventConsumer(
            String name,
            List<String> topics,
            Supplier<Consumer<byte[], byte[]>> consumerSupplier,
            EventProcessor processor,
            boolean autoStartup) {
        this(
                name,
                topics,
                consumerSupplier,
                processor,
                ConsumerRecoveryConfig.builder().build(),
                autoStartup);
    }

    public KafkaEventConsumer(
            String name,
            List<String> topics,
            Supplier<Consumer<byte[], byte[]>> consumerSupplier,
            EventProcessor processor,
            ConsumerRecoveryConfig recovery,
            boolean autoStartup) {
        this.name = name;
        this.topics = List.copyOf(topics);
        this.consumerSupplier = consumerSupplier;
        this.processor = processor;
        this.recovery = recovery;
        this.autoStartup = autoStartup;
    }

    public String getName() {
        return name;
    }

    public long getRecreations() {
        return recreations;
    }

    int getAttempts() {
        return attempts;
    }

    @Override
    public synchronized void start() {
        if (running) {
            return;
        }
        running = true;
        stopSignal = new CountDownLatch(1);
        openClient();
        thread = Thread.ofPlatform().name("kumi-consumer-" + name).start(this::runLoop);
        log.info("[c=KafkaEventConsumer][m=start] Consumer started - name={}, topics={}", name, topics);
    }

    @Override
    public synchronized void stop() {
        if (!running) {
            return;
        }
        running = false;
        processor.requestStop();
        stopSignal.countDown();
        Consumer<byte[], byte[]> current = consumer;
        if (current != null) {
            current.wakeup();
        }
        try {
            thread.join(STOP_TIMEOUT);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
        log.info("[c=KafkaEventConsumer][m=stop] Consumer stopped - name={}", name);
    }

    @Override
    public boolean isRunning() {
        return running;
    }

    @Override
    public boolean isAutoStartup() {
        return autoStartup;
    }

    private void runLoop() {
        markProgress(Map.of(), System.nanoTime());
        try {
            while (running) {
                pollOnce();
            }
        } finally {
            closeClient(consumer);
            consumer = null;
        }
    }

    private void pollOnce() {
        try {
            if (consumer == null) {
                openClient();
            }
            ConsumerRecords<byte[], byte[]> records = consumer.poll(POLL_TIMEOUT);
            Map<TopicPartition, OffsetAndMetadata> processed = processRecords(records);
            commitProcessed(processed);
            if (!processed.isEmpty()) {
                markProgress(lastPositions, System.nanoTime());
            }
            checkProgress();
        } catch (WakeupException e) {
            log.debug("[c=KafkaEventConsumer][m=pollOnce] Consumer woken up - name={}", name);
        } catch (RuntimeException e) {
            if (running) {
                recoverFromFailure(e);
            }
        }
    }

    private Map<TopicPartition, OffsetAndMetadata> processRecords(ConsumerRecords<byte[], byte[]> records) {
        Map<TopicPartition, OffsetAndMetadata> processed = new HashMap<>();
        for (TopicPartition partition : records.partitions()) {
            for (ConsumerRecord<byte[], byte[]> record : records.records(partition)) {
                if (processor.isStopping() || !processor.processRecord(record)) {
                    consumer.seek(partition, record.offset());
                    break;
                }
                processed.put(partition, new OffsetAndMetadata(record.offset() + 1));
            }
        }
        return processed;
    }

    private void commitProcessed(Map<TopicPartition, OffsetAndMetadata> offsets) {
        if (offsets.isEmpty()) {
            return;
        }
        try {
            consumer.commitSync(offsets);
        } catch (WakeupException e) {
            consumer.commitSync(offsets);
            throw e;
        } catch (RuntimeException e) {
            log.warn(
                    "[c=KafkaEventConsumer][m=commitProcessed] Offset commit failed - name={}, partitions={}",
                    name,
                    offsets.size(),
                    e);
        }
    }

    private void checkProgress() {
        long now = System.nanoTime();
        if (now < nextCheckNanos) {
            return;
        }
        nextCheckNanos = now + recovery.checkInterval().toNanos();
        Map<TopicPartition, Long> positions = readPositions();
        long lag = readLag(positions);
        if (lag == 0 || !positions.equals(lastPositions)) {
            markProgress(positions, now);
            return;
        }
        Duration stalledFor = Duration.ofNanos(now - lastProgressNanos);
        if (stalledFor.compareTo(recovery.stallTimeout()) >= 0) {
            recreateClient("stalled", lag, stalledFor, null);
            lastProgressNanos = System.nanoTime();
        }
    }

    private Map<TopicPartition, Long> readPositions() {
        Map<TopicPartition, Long> positions = new HashMap<>();
        for (TopicPartition partition : consumer.assignment()) {
            try {
                positions.put(partition, consumer.position(partition, OFFSETS_TIMEOUT));
            } catch (KafkaException e) {
                positions.put(partition, UNKNOWN);
            }
        }
        return positions;
    }

    private long readLag(Map<TopicPartition, Long> positions) {
        if (positions.isEmpty()) {
            return 0;
        }
        if (positions.containsValue(UNKNOWN)) {
            return UNKNOWN;
        }
        try {
            Map<TopicPartition, Long> endOffsets = consumer.endOffsets(positions.keySet(), OFFSETS_TIMEOUT);
            long lag = 0;
            for (Map.Entry<TopicPartition, Long> position : positions.entrySet()) {
                Long end = endOffsets.get(position.getKey());
                if (end == null) {
                    return UNKNOWN;
                }
                lag += Math.max(0, end - position.getValue());
            }
            return lag;
        } catch (KafkaException e) {
            log.debug("[c=KafkaEventConsumer][m=readLag] End offsets unavailable - name={}", name, e);
            return UNKNOWN;
        }
    }

    private void markProgress(Map<TopicPartition, Long> positions, long now) {
        lastPositions = positions;
        lastProgressNanos = now;
        attempts = 0;
    }

    private void recoverFromFailure(RuntimeException failure) {
        recreateClient("client_failure", UNKNOWN, null, failure);
        Duration backoff = computeBackoff(attempts);
        log.warn(
                "[c=KafkaEventConsumer][m=recoverFromFailure] Waiting before reopening the client - name={}, attempt={}, backoff={}",
                name,
                attempts,
                backoff);
        waitBackoff(backoff);
    }

    Duration computeBackoff(int attempt) {
        Duration delay = recovery.initialBackoff();
        for (int i = 1; i < attempt && delay.compareTo(recovery.maxBackoff()) < 0; i++) {
            delay = delay.multipliedBy(2);
        }
        return delay.compareTo(recovery.maxBackoff()) < 0 ? delay : recovery.maxBackoff();
    }

    private void recreateClient(String reason, long lag, Duration stalledFor, RuntimeException cause) {
        attempts++;
        recreations++;
        log.error(
                "[c=KafkaEventConsumer][m=recreateClient] Recreating consumer client - name={}, reason={}, attempt={}, recreations={}, lag={}, stalledFor={}",
                name,
                reason,
                attempts,
                recreations,
                lag,
                stalledFor,
                cause);
        Consumer<byte[], byte[]> previous = consumer;
        consumer = null;
        closeClient(previous);
    }

    private void openClient() {
        Consumer<byte[], byte[]> created = consumerSupplier.get();
        created.subscribe(topics);
        consumer = created;
        nextCheckNanos = System.nanoTime() + recovery.checkInterval().toNanos();
    }

    private void closeClient(Consumer<byte[], byte[]> client) {
        if (client == null) {
            return;
        }
        Thread closer = Thread.ofVirtual().name("kumi-consumer-close-" + name).start(() -> {
            try {
                client.close(CloseOptions.timeout(recovery.closeTimeout()));
            } catch (RuntimeException e) {
                log.warn("[c=KafkaEventConsumer][m=closeClient] Consumer close failed - name={}", name, e);
            }
        });
        try {
            if (!closer.join(recovery.closeTimeout().plus(CLOSE_GRACE))) {
                log.warn(
                        "[c=KafkaEventConsumer][m=closeClient] Consumer did not close in time, abandoning it - name={}, timeout={}",
                        name,
                        recovery.closeTimeout());
            }
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }

    private void waitBackoff(Duration backoff) {
        try {
            stopSignal.await(backoff.toMillis(), TimeUnit.MILLISECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }
}
