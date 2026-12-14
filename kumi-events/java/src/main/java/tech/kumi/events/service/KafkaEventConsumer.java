package tech.kumi.events.service;

import java.time.Duration;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.function.Supplier;
import lombok.extern.slf4j.Slf4j;
import org.apache.kafka.clients.consumer.Consumer;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.apache.kafka.clients.consumer.ConsumerRecords;
import org.apache.kafka.clients.consumer.OffsetAndMetadata;
import org.apache.kafka.common.TopicPartition;
import org.apache.kafka.common.errors.WakeupException;
import org.springframework.context.SmartLifecycle;

@Slf4j
public class KafkaEventConsumer implements SmartLifecycle {

    private static final Duration POLL_TIMEOUT = Duration.ofMillis(500);
    private static final Duration STOP_TIMEOUT = Duration.ofSeconds(30);

    private final String name;
    private final List<String> topics;
    private final Supplier<Consumer<byte[], byte[]>> consumerSupplier;
    private final EventProcessor processor;
    private final boolean autoStartup;

    private volatile boolean running;
    private Consumer<byte[], byte[]> consumer;
    private Thread thread;

    public KafkaEventConsumer(
            String name,
            List<String> topics,
            Supplier<Consumer<byte[], byte[]>> consumerSupplier,
            EventProcessor processor,
            boolean autoStartup) {
        this.name = name;
        this.topics = List.copyOf(topics);
        this.consumerSupplier = consumerSupplier;
        this.processor = processor;
        this.autoStartup = autoStartup;
    }

    public String getName() {
        return name;
    }

    @Override
    public synchronized void start() {
        if (running) {
            return;
        }
        running = true;
        consumer = consumerSupplier.get();
        consumer.subscribe(topics);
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
        consumer.wakeup();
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
        try {
            while (running) {
                ConsumerRecords<byte[], byte[]> records = consumer.poll(POLL_TIMEOUT);
                commitProcessed(processRecords(records));
            }
        } catch (WakeupException e) {
            log.debug("[c=KafkaEventConsumer][m=runLoop] Consumer woken up - name={}", name);
        } catch (RuntimeException e) {
            log.error("[c=KafkaEventConsumer][m=runLoop] Consumer failed - name={}", name, e);
        } finally {
            consumer.close();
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
}
