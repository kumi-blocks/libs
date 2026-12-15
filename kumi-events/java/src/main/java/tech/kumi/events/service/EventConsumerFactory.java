package tech.kumi.events.service;

import java.time.Clock;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import lombok.RequiredArgsConstructor;
import org.apache.kafka.clients.consumer.ConsumerConfig;
import org.apache.kafka.clients.consumer.KafkaConsumer;
import org.apache.kafka.clients.producer.Producer;
import org.apache.kafka.common.serialization.ByteArrayDeserializer;
import tech.kumi.events.entity.ConsumerRecoveryConfig;
import tech.kumi.events.entity.EventConsumerConfig;
import tech.kumi.tenancy.service.EventTenantService;

@RequiredArgsConstructor
public class EventConsumerFactory {

    private static final int MAX_POLL_RECORDS = 100;

    private final List<String> brokers;
    private final Producer<byte[], byte[]> producer;
    private final IEventDeduper deduper;
    private final EventTenantService eventTenantService;
    private final Clock clock;
    private final boolean workerEnabled;

    public KafkaEventConsumer createConsumer(EventConsumerConfig config, IEventHandler handler) {
        EventProcessor processor = new EventProcessor(config, deduper, handler, producer, eventTenantService, clock);
        Map<String, Object> properties = buildConsumerProperties(config.name());
        return new KafkaEventConsumer(
                config.name(),
                config.topics(),
                () -> new KafkaConsumer<>(properties, new ByteArrayDeserializer(), new ByteArrayDeserializer()),
                processor,
                ConsumerRecoveryConfig.builder()
                        .stallTimeout(config.stallTimeout())
                        .build(),
                workerEnabled);
    }

    private Map<String, Object> buildConsumerProperties(String group) {
        Map<String, Object> properties = new HashMap<>();
        properties.put(ConsumerConfig.BOOTSTRAP_SERVERS_CONFIG, String.join(",", brokers));
        properties.put(ConsumerConfig.GROUP_ID_CONFIG, group);
        properties.put(ConsumerConfig.ENABLE_AUTO_COMMIT_CONFIG, false);
        properties.put(ConsumerConfig.AUTO_OFFSET_RESET_CONFIG, "earliest");
        properties.put(ConsumerConfig.MAX_POLL_RECORDS_CONFIG, MAX_POLL_RECORDS);
        properties.put(ConsumerConfig.ALLOW_AUTO_CREATE_TOPICS_CONFIG, true);
        return properties;
    }
}
