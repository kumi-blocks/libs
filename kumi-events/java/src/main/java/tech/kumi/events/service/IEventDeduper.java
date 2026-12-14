package tech.kumi.events.service;

import java.util.UUID;

public interface IEventDeduper {

    boolean processOnce(String consumer, UUID eventId, Runnable effect);
}
