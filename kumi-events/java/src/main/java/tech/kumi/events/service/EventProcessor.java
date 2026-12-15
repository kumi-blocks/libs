package tech.kumi.events.service;

import java.nio.ByteBuffer;
import java.nio.CharBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.CharsetDecoder;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.time.Clock;
import java.time.Duration;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Objects;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import lombok.extern.slf4j.Slf4j;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.apache.kafka.clients.producer.Producer;
import org.apache.kafka.clients.producer.ProducerRecord;
import org.apache.kafka.common.header.Header;
import org.apache.kafka.common.header.internals.RecordHeaders;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;
import tech.kumi.events.entity.CloudEvent;
import tech.kumi.events.entity.EventConsumerConfig;
import tech.kumi.events.exception.PermanentEventException;
import tech.kumi.events.mapper.CloudEventRecordMapper;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;
import tech.kumi.tenancy.service.EventTenantService;

@Slf4j
public class EventProcessor {

    public static final String DEAD_LETTER_SUFFIX = ".dlq";
    public static final String HEADER_DEAD_LETTER_REASON = "kumi_dlq_reason";
    public static final String HEADER_DEAD_LETTER_ATTEMPTS = "kumi_dlq_attempts";
    public static final String HEADER_DEAD_LETTER_CONSUMER = "kumi_dlq_consumer";
    public static final String HEADER_DEAD_LETTER_TOPIC = "kumi_dlq_topic";
    public static final String HEADER_DEAD_LETTER_PARTITION = "kumi_dlq_partition";
    public static final String HEADER_DEAD_LETTER_OFFSET = "kumi_dlq_offset";
    public static final String HEADER_DEAD_LETTER_TIME = "kumi_dlq_time";

    private static final String DEAD_LETTER_PREFIX = "kumi_dlq_";
    private static final int MAX_REASON_BYTES = 2048;
    private static final Duration DELIVERY_TIMEOUT = Duration.ofSeconds(10);

    private final EventConsumerConfig config;
    private final IEventDeduper deduper;
    private final IEventHandler handler;
    private final Producer<byte[], byte[]> producer;
    private final EventTenantService eventTenantService;
    private final Clock clock;
    private final CountDownLatch stopSignal = new CountDownLatch(1);

    public EventProcessor(
            EventConsumerConfig config,
            IEventDeduper deduper,
            IEventHandler handler,
            Producer<byte[], byte[]> producer,
            EventTenantService eventTenantService,
            Clock clock) {
        this.config = config;
        this.deduper = deduper;
        this.handler = handler;
        this.producer = producer;
        this.eventTenantService = eventTenantService;
        this.clock = clock;
    }

    public void requestStop() {
        stopSignal.countDown();
    }

    public boolean isStopping() {
        return stopSignal.getCount() == 0;
    }

    public boolean processRecord(ConsumerRecord<byte[], byte[]> record) {
        CloudEvent event;
        try {
            event = CloudEventRecordMapper.toCloudEvent(record.headers(), record.value());
        } catch (RuntimeException e) {
            return sendToDeadLetter(record, e, 0);
        }
        int attempt = 1;
        while (true) {
            RuntimeException failure = processEvent(event);
            if (failure == null) {
                return true;
            }
            if (failure instanceof PermanentEventException || attempt >= config.maxAttempts() || isStopping()) {
                return !isStopping() && sendToDeadLetter(record, failure, attempt);
            }
            log.warn(
                    "[c=EventProcessor][m=processRecord] Event processing failed, retrying - eventId={}, eventType={}, attempt={}, error={}",
                    event.id(),
                    event.type(),
                    attempt,
                    failure.getMessage());
            if (!waitBackoff(attempt)) {
                return false;
            }
            attempt++;
        }
    }

    Duration computeBackoff(int attempt) {
        Duration delay = config.initialBackoff();
        for (int i = 1; i < attempt && delay.compareTo(config.maxBackoff()) < 0; i++) {
            delay = delay.multipliedBy(2);
        }
        return delay.compareTo(config.maxBackoff()) < 0 ? delay : config.maxBackoff();
    }

    private RuntimeException processEvent(CloudEvent event) {
        try {
            Tenant tenant = restoreTenant(event);
            boolean duplicate = TenantContext.callWithTenant(
                    tenant, () -> deduper.processOnce(config.name(), event.id(), () -> handler.handleEvent(event)));
            if (duplicate) {
                log.debug("[c=EventProcessor][m=processEvent] Duplicate event skipped - eventId={}", event.id());
            }
            return null;
        } catch (RuntimeException e) {
            return e;
        }
    }

    private Tenant restoreTenant(CloudEvent event) {
        try {
            return eventTenantService.restoreTenant(Map.of(
                    EventTenantService.EVENT_TENANT_EXTENSION, event.tenantId().toString()));
        } catch (KumiException e) {
            if (e.hasCode(ErrorCode.TENANT_NOT_RESOLVED)) {
                throw new PermanentEventException(e);
            }
            throw e;
        }
    }

    private boolean sendToDeadLetter(ConsumerRecord<byte[], byte[]> record, Throwable cause, int attempts) {
        ProducerRecord<byte[], byte[]> dead = buildDeadLetter(record, cause, attempts);
        for (int attempt = 1; ; attempt++) {
            try {
                producer.send(dead).get(DELIVERY_TIMEOUT.toMillis(), TimeUnit.MILLISECONDS);
                log.error(
                        "[c=EventProcessor][m=sendToDeadLetter] Event sent to dead letter topic - topic={}, partition={}, offset={}, attempts={}, error={}",
                        dead.topic(),
                        record.partition(),
                        record.offset(),
                        attempts,
                        cause.getMessage());
                return true;
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return false;
            } catch (ExecutionException | TimeoutException | RuntimeException e) {
                log.error(
                        "[c=EventProcessor][m=sendToDeadLetter] Dead letter publish failed - topic={}, attempt={}",
                        dead.topic(),
                        attempt,
                        e);
                if (!waitBackoff(attempt)) {
                    return false;
                }
            }
        }
    }

    private ProducerRecord<byte[], byte[]> buildDeadLetter(
            ConsumerRecord<byte[], byte[]> record, Throwable cause, int attempts) {
        RecordHeaders headers = new RecordHeaders();
        for (Header header : record.headers()) {
            if (!header.key().startsWith(DEAD_LETTER_PREFIX)) {
                headers.add(header);
            }
        }
        Map<String, String> added = new LinkedHashMap<>();
        added.put(HEADER_DEAD_LETTER_REASON, truncateReason(readReason(cause)));
        added.put(HEADER_DEAD_LETTER_ATTEMPTS, Integer.toString(attempts));
        added.put(HEADER_DEAD_LETTER_CONSUMER, config.name());
        added.put(HEADER_DEAD_LETTER_TOPIC, record.topic());
        added.put(HEADER_DEAD_LETTER_PARTITION, Integer.toString(record.partition()));
        added.put(HEADER_DEAD_LETTER_OFFSET, Long.toString(record.offset()));
        added.put(HEADER_DEAD_LETTER_TIME, CloudEventRecordMapper.formatTime(clock.instant()));
        added.forEach((key, value) -> headers.add(key, value.getBytes(StandardCharsets.UTF_8)));
        return new ProducerRecord<>(record.topic() + DEAD_LETTER_SUFFIX, null, record.key(), record.value(), headers);
    }

    private static String readReason(Throwable cause) {
        Throwable reason =
                cause instanceof PermanentEventException && cause.getCause() != null ? cause.getCause() : cause;
        return Objects.requireNonNullElse(reason.getMessage(), reason.toString());
    }

    static String truncateReason(String reason) {
        byte[] bytes = reason.getBytes(StandardCharsets.UTF_8);
        if (bytes.length <= MAX_REASON_BYTES) {
            return reason;
        }
        CharsetDecoder decoder = StandardCharsets.UTF_8
                .newDecoder()
                .onMalformedInput(CodingErrorAction.IGNORE)
                .onUnmappableCharacter(CodingErrorAction.IGNORE);
        try {
            CharBuffer decoded = decoder.decode(ByteBuffer.wrap(bytes, 0, MAX_REASON_BYTES));
            return decoded.toString();
        } catch (CharacterCodingException e) {
            return "";
        }
    }

    private boolean waitBackoff(int attempt) {
        try {
            return !stopSignal.await(computeBackoff(attempt).toMillis(), TimeUnit.MILLISECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return false;
        }
    }
}
