package tech.kumi.events.service;

import static org.assertj.core.api.Assertions.assertThat;

import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Proxy;
import java.nio.charset.StandardCharsets;
import java.time.Clock;
import java.time.Duration;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.Supplier;
import org.apache.kafka.clients.consumer.Consumer;
import org.apache.kafka.clients.consumer.ConsumerConfig;
import org.apache.kafka.clients.consumer.ConsumerRecords;
import org.apache.kafka.clients.consumer.KafkaConsumer;
import org.apache.kafka.clients.producer.Producer;
import org.apache.kafka.common.serialization.ByteArrayDeserializer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import tech.kumi.events.entity.ConsumerRecoveryConfig;
import tech.kumi.events.entity.EventConsumerConfig;
import tech.kumi.events.repository.InboxRepository;
import tech.kumi.events.support.EventsFixture;
import tech.kumi.events.support.PostgresTestDatabase;
import tech.kumi.store.entity.OutboxMessage;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;
import tech.kumi.tenancy.service.EventTenantService;

class StalledConsumerIntegrationTest extends EventsFixture {

    private static final String TOPIC = "kumi.it.stall";
    private static final String GROUP = "it-stall";
    private static final int EVENTS = 9;

    private final Producer<byte[], byte[]> producer = BROKER.createProducer();
    private final Tenant one = PostgresTestDatabase.newTenant(PostgresTestDatabase.SCHEMA_ONE);
    private final OutboxRelayService relay =
            new OutboxRelayService(transactions, outbox, lockRepository, producer, SOURCE, 100, Duration.ofSeconds(10));
    private final AtomicInteger clients = new AtomicInteger();
    private final AtomicInteger processedBeforeStall = new AtomicInteger();
    private KafkaEventConsumer consumer;

    @AfterEach
    void stopConsumer() {
        if (consumer != null) {
            consumer.stop();
        }
        producer.close();
    }

    @Test
    void stalledClientIsRecreatedWithoutSkippingOrRepeatingEffects() {
        BROKER.createTopic(TOPIC, 3);
        OutboxMessage[] messages = new OutboxMessage[EVENTS];
        for (int i = 0; i < EVENTS; i++) {
            messages[i] = buildMessage(TOPIC, "t" + i, 1);
        }
        writeOutbox(one, messages);
        relay.relayPending(one);
        List<String> effects = new CopyOnWriteArrayList<>();
        EventConsumerConfig config =
                EventConsumerConfig.builder().name(GROUP).topics(List.of(TOPIC)).build();
        EventProcessor processor = new EventProcessor(
                config,
                new PostgresEventDeduper(transactions, new InboxRepository(dataSource)),
                event -> effects.add(new String(event.data(), StandardCharsets.UTF_8)),
                producer,
                new EventTenantService(id -> one),
                Clock.systemUTC());
        consumer = new KafkaEventConsumer(
                GROUP,
                config.topics(),
                this::createClient,
                processor,
                ConsumerRecoveryConfig.builder()
                        .stallTimeout(Duration.ofSeconds(2))
                        .checkInterval(Duration.ofMillis(200))
                        .build(),
                true);

        consumer.start();

        waitFor("committed offset", () -> BROKER.readCommittedOffset(GROUP, TOPIC) == EVENTS);
        assertThat(processedBeforeStall.get()).isPositive();
        assertThat(consumer.getRecreations()).isEqualTo(1);
        assertThat(clients.get()).isEqualTo(2);
        assertThat(effects).hasSize(EVENTS).doesNotHaveDuplicates();
        assertThat(TenantContext.callWithTenant(
                        one,
                        () -> transactions.callInTransaction(() -> jdbc.queryForObject(
                                "SELECT count(*) FROM inbox WHERE consumer = ?", Integer.class, GROUP))))
                .isEqualTo(EVENTS);
    }

    private Consumer<byte[], byte[]> createClient() {
        Map<String, Object> properties = new HashMap<>();
        properties.put(ConsumerConfig.BOOTSTRAP_SERVERS_CONFIG, BROKER.getBootstrapServers());
        properties.put(ConsumerConfig.GROUP_ID_CONFIG, GROUP);
        properties.put(ConsumerConfig.ENABLE_AUTO_COMMIT_CONFIG, false);
        properties.put(ConsumerConfig.AUTO_OFFSET_RESET_CONFIG, "earliest");
        properties.put(ConsumerConfig.MAX_POLL_RECORDS_CONFIG, 3);
        KafkaConsumer<byte[], byte[]> client =
                new KafkaConsumer<>(properties, new ByteArrayDeserializer(), new ByteArrayDeserializer());
        return clients.incrementAndGet() == 1 ? stallAfterFirstBatch(client) : client;
    }

    @SuppressWarnings("unchecked")
    private Consumer<byte[], byte[]> stallAfterFirstBatch(Consumer<byte[], byte[]> client) {
        Supplier<Boolean> stalled = () -> processedBeforeStall.get() > 0;
        return (Consumer<byte[], byte[]>) Proxy.newProxyInstance(
                Consumer.class.getClassLoader(), new Class<?>[] {Consumer.class}, (proxy, method, args) -> {
                    if (method.getName().equals("commitSync")) {
                        return null;
                    }
                    if (method.getName().equals("poll") && stalled.get()) {
                        Thread.sleep((Duration) args[0]);
                        return ConsumerRecords.empty();
                    }
                    Object result = invoke(client, method, args);
                    if (method.getName().equals("poll")) {
                        processedBeforeStall.addAndGet(((ConsumerRecords<?, ?>) result).count());
                    }
                    return result;
                });
    }

    private static Object invoke(Object target, Method method, Object[] args) throws Throwable {
        try {
            return method.invoke(target, args);
        } catch (InvocationTargetException e) {
            throw e.getCause();
        }
    }
}
