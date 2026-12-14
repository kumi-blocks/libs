package tech.kumi.events.config;

import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import lombok.Data;
import org.springframework.boot.context.properties.ConfigurationProperties;
import tech.kumi.events.service.OutboxRelayService;
import tech.kumi.events.service.OutboxRelayWorker;

@Data
@ConfigurationProperties(prefix = "kumi.events")
public class KumiEventsProperties {

    private List<String> brokers = new ArrayList<>();
    private String source;
    private Relay relay = new Relay();

    @Data
    public static class Relay {

        private int batchSize = OutboxRelayService.DEFAULT_BATCH_SIZE;
        private Duration publishTimeout = OutboxRelayService.DEFAULT_PUBLISH_TIMEOUT;
        private Duration drainTimeout = OutboxRelayWorker.DEFAULT_DRAIN_TIMEOUT;
        private Duration pollInterval = OutboxRelayWorker.DEFAULT_POLL_INTERVAL;
    }
}
