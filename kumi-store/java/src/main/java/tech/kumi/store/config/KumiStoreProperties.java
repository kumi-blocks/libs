package tech.kumi.store.config;

import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import lombok.Data;
import org.springframework.boot.context.properties.ConfigurationProperties;
import tech.kumi.store.service.IdempotencyService;

@Data
@ConfigurationProperties(prefix = "kumi.store")
public class KumiStoreProperties {

    private List<String> schemaSuffixes = new ArrayList<>();
    private Duration idempotencyRetention = IdempotencyService.DEFAULT_RETENTION;
}
