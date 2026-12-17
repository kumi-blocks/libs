package tech.kumi.events.service;

import java.time.Duration;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.Deque;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.function.BooleanSupplier;
import lombok.extern.slf4j.Slf4j;
import org.apache.kafka.clients.producer.Producer;
import org.apache.kafka.clients.producer.ProducerRecord;
import org.apache.kafka.clients.producer.RecordMetadata;
import tech.kumi.events.entity.RelayBatchResult;
import tech.kumi.events.exception.OutboxPublishException;
import tech.kumi.events.exception.RelayDrainExpiredException;
import tech.kumi.events.mapper.CloudEventRecordMapper;
import tech.kumi.events.repository.OutboxLockRepository;
import tech.kumi.store.entity.OutboxMessage;
import tech.kumi.store.repository.OutboxRepository;
import tech.kumi.store.service.TenantTransactionService;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;

@Slf4j
public class OutboxRelayService {

    public static final int DEFAULT_BATCH_SIZE = 100;
    public static final Duration DEFAULT_PUBLISH_TIMEOUT = Duration.ofSeconds(10);

    private final TenantTransactionService transactionService;
    private final OutboxRepository outboxRepository;
    private final OutboxLockRepository lockRepository;
    private final Producer<byte[], byte[]> producer;
    private final String source;
    private final int batchSize;
    private final Duration publishTimeout;

    public OutboxRelayService(
            TenantTransactionService transactionService,
            OutboxRepository outboxRepository,
            OutboxLockRepository lockRepository,
            Producer<byte[], byte[]> producer,
            String source,
            int batchSize,
            Duration publishTimeout) {
        if (source == null || source.isEmpty()) {
            throw new IllegalArgumentException("relay: source is required");
        }
        this.transactionService = transactionService;
        this.outboxRepository = outboxRepository;
        this.lockRepository = lockRepository;
        this.producer = producer;
        this.source = source;
        this.batchSize = batchSize > 0 ? batchSize : DEFAULT_BATCH_SIZE;
        this.publishTimeout =
                publishTimeout != null && publishTimeout.isPositive() ? publishTimeout : DEFAULT_PUBLISH_TIMEOUT;
    }

    public void relayPending(Tenant tenant) {
        relayPending(tenant, () -> true);
    }

    public void relayPending(Tenant tenant, BooleanSupplier active) {
        while (active.getAsBoolean()) {
            RelayBatchResult result = relayBatch(tenant);
            if (!result.failures().isEmpty()) {
                throw new OutboxPublishException(String.join("; ", result.failures()));
            }
            if (result.fetched() < batchSize) {
                return;
            }
        }
    }

    public RelayBatchResult relayBatch(Tenant tenant) {
        List<OutboxMessage> fetched = new ArrayList<>();
        try {
            return TenantContext.callWithTenant(
                    tenant,
                    () -> transactionService.callInTransaction(() -> {
                        fetched.clear();
                        if (!lockRepository.tryLockOutbox()) {
                            return new RelayBatchResult(0, List.of());
                        }
                        fetched.addAll(outboxRepository.fetchPending(batchSize));
                        return publishBatch(fetched);
                    }));
        } catch (RelayDrainExpiredException e) {
            log.warn(
                    "[c=OutboxRelayService][m=relayBatch] Drain timeout expired, batch returned to pending - messages={}",
                    fetched.size());
            return new RelayBatchResult(fetched.size(), List.of());
        }
    }

    private RelayBatchResult publishBatch(List<OutboxMessage> messages) {
        List<UUID> published = new ArrayList<>();
        List<Failure> failures = new ArrayList<>();
        publishByKey(messages, published, failures);
        outboxRepository.markPublished(published);
        List<String> reasons = new ArrayList<>();
        for (Failure failure : failures) {
            log.warn(
                    "[c=OutboxRelayService][m=publishBatch] Publish failed - eventId={}, topic={}, attempts={}, error={}",
                    failure.message().id(),
                    failure.message().topic(),
                    failure.message().attempts() + 1,
                    failure.cause().getMessage());
            outboxRepository.markFailed(failure.message().id(), failure.cause());
            reasons.add("relay: publish " + failure.message().id() + ": "
                    + failure.cause().getMessage());
        }
        return new RelayBatchResult(messages.size(), reasons);
    }

    private void publishByKey(List<OutboxMessage> messages, List<UUID> published, List<Failure> failures) {
        Map<String, Deque<OutboxMessage>> queues = groupByKey(messages);
        while (!queues.isEmpty()) {
            List<Pending> wave = new ArrayList<>();
            for (Map.Entry<String, Deque<OutboxMessage>> entry : new ArrayList<>(queues.entrySet())) {
                OutboxMessage head = entry.getValue().peekFirst();
                try {
                    wave.add(new Pending(entry.getKey(), head, CloudEventRecordMapper.toProducerRecord(source, head)));
                } catch (RuntimeException e) {
                    failures.add(new Failure(head, e));
                    queues.remove(entry.getKey());
                }
            }
            for (Sent sent : sendWave(wave)) {
                if (sent.cause() != null) {
                    failures.add(new Failure(sent.pending().message(), sent.cause()));
                    queues.remove(sent.pending().key());
                    continue;
                }
                published.add(sent.pending().message().id());
                Deque<OutboxMessage> queue = queues.get(sent.pending().key());
                queue.removeFirst();
                if (queue.isEmpty()) {
                    queues.remove(sent.pending().key());
                }
            }
        }
    }

    private List<Sent> sendWave(List<Pending> wave) {
        wave.sort(Comparator.comparing(Pending::key));
        List<Future<RecordMetadata>> futures = new ArrayList<>(wave.size());
        for (Pending pending : wave) {
            futures.add(sendRecord(pending.record()));
        }
        long deadline = System.nanoTime() + publishTimeout.toNanos();
        List<Sent> results = new ArrayList<>(wave.size());
        for (int i = 0; i < wave.size(); i++) {
            results.add(new Sent(wave.get(i), awaitSend(futures.get(i), deadline)));
        }
        return results;
    }

    private Future<RecordMetadata> sendRecord(ProducerRecord<byte[], byte[]> record) {
        try {
            return producer.send(record);
        } catch (RuntimeException e) {
            return CompletableFuture.failedFuture(e);
        }
    }

    private static Throwable awaitSend(Future<RecordMetadata> future, long deadline) {
        try {
            future.get(Math.max(deadline - System.nanoTime(), 0), TimeUnit.NANOSECONDS);
            return null;
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new RelayDrainExpiredException("relay: drain timeout expired");
        } catch (ExecutionException e) {
            return e.getCause();
        } catch (TimeoutException e) {
            return new TimeoutException("relay: publish timed out");
        } catch (RuntimeException e) {
            return e;
        }
    }

    private static Map<String, Deque<OutboxMessage>> groupByKey(List<OutboxMessage> messages) {
        Map<String, List<OutboxMessage>> grouped = new LinkedHashMap<>();
        for (OutboxMessage message : messages) {
            String key = CloudEventRecordMapper.buildPartitionKey(message.tenantId(), message.aggregateId());
            grouped.computeIfAbsent(key, ignored -> new ArrayList<>()).add(message);
        }
        Map<String, Deque<OutboxMessage>> queues = new LinkedHashMap<>();
        grouped.forEach((key, list) -> {
            list.sort(Comparator.comparingLong(OutboxMessage::aggregateVersion));
            queues.put(key, new ArrayDeque<>(list));
        });
        return queues;
    }

    private record Pending(String key, OutboxMessage message, ProducerRecord<byte[], byte[]> record) {}

    private record Sent(Pending pending, Throwable cause) {}

    private record Failure(OutboxMessage message, Throwable cause) {}
}
