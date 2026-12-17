package tech.kumi.runtime.config;

import java.net.InetSocketAddress;
import java.util.LinkedHashMap;
import java.util.Map;
import org.springframework.boot.EnvironmentPostProcessor;
import org.springframework.boot.SpringApplication;
import org.springframework.core.Ordered;
import org.springframework.core.env.ConfigurableEnvironment;
import org.springframework.core.env.MapPropertySource;
import tech.kumi.runtime.entity.RuntimeConfig;

public class RuntimeEnvironmentPostProcessor implements EnvironmentPostProcessor, Ordered {

    public static final String PROPERTY_SOURCE = "kumiRuntime";
    public static final String WORKER_ENABLED = "kumi.worker.enabled";
    public static final String API_ENABLED = "kumi.api.enabled";

    @Override
    public void postProcessEnvironment(ConfigurableEnvironment environment, SpringApplication application) {
        RuntimeConfig config = RuntimeConfig.readConfig(environment::getProperty);
        Map<String, Object> properties = new LinkedHashMap<>();
        InetSocketAddress http = RuntimeConfig.parseAddress(config.httpAddr());
        properties.put("server.port", http.getPort());
        if (!http.getAddress().isAnyLocalAddress()) {
            properties.put("server.address", http.getHostString());
        }
        properties.put("server.shutdown", "graceful");
        properties.put(
                "spring.lifecycle.timeout-per-shutdown-phase",
                config.shutdownTimeout().toString());
        properties.put(API_ENABLED, config.runMode().runsApi());
        properties.put(WORKER_ENABLED, config.runMode().runsWorker());
        if (!config.runMode().runsApi()) {
            properties.put("spring.main.web-application-type", "none");
        }
        String level = environment.getProperty("LOG_LEVEL");
        if (level != null && !level.isBlank()) {
            properties.put("logging.level.root", level);
        }
        String brokers = environment.getProperty("KAFKA_BROKERS");
        if (brokers != null && !brokers.isBlank()) {
            properties.put("kumi.events.brokers", brokers);
        }
        String serviceName = environment.getProperty("OTEL_SERVICE_NAME");
        if (serviceName != null && !serviceName.isBlank()) {
            properties.put("spring.application.name", serviceName);
        }
        String endpoint = environment.getProperty("OTEL_EXPORTER_OTLP_ENDPOINT");
        boolean exportTraces = !config.otelDisabled() && endpoint != null && !endpoint.isBlank();
        properties.put("management.tracing.sampling.probability", 1.0);
        properties.put("management.tracing.export.enabled", exportTraces);
        properties.put("management.opentelemetry.logging.export.otlp.enabled", false);
        if (exportTraces) {
            properties.put(
                    "management.opentelemetry.tracing.export.otlp.endpoint", stripSlash(endpoint) + "/v1/traces");
        }
        environment.getPropertySources().addLast(new MapPropertySource(PROPERTY_SOURCE, properties));
    }

    @Override
    public int getOrder() {
        return Ordered.LOWEST_PRECEDENCE;
    }

    private static String stripSlash(String value) {
        return value.endsWith("/") ? value.substring(0, value.length() - 1) : value;
    }
}
