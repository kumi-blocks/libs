package tech.kumi.events.service;

import tech.kumi.events.entity.CloudEvent;

public interface IEventHandler {

    void handleEvent(CloudEvent event);
}
