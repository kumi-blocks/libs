package tech.kumi.events.service;

import java.util.UUID;
import lombok.RequiredArgsConstructor;
import lombok.extern.slf4j.Slf4j;
import tech.kumi.events.repository.InboxRepository;
import tech.kumi.store.service.TenantTransactionService;

@Slf4j
@RequiredArgsConstructor
public class PostgresEventDeduper implements IEventDeduper {

    private final TenantTransactionService transactionService;
    private final InboxRepository inboxRepository;

    @Override
    public boolean processOnce(String consumer, UUID eventId, Runnable effect) {
        return transactionService.callInTransaction(() -> {
            if (!inboxRepository.insertEvent(consumer, eventId)) {
                log.debug(
                        "[c=PostgresEventDeduper][m=processOnce] Duplicate event skipped - consumer={}, eventId={}",
                        consumer,
                        eventId);
                return true;
            }
            effect.run();
            return false;
        });
    }
}
