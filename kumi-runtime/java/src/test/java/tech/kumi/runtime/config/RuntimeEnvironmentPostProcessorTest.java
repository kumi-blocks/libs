package tech.kumi.runtime.config;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.Map;
import org.junit.jupiter.api.Test;
import org.springframework.boot.SpringApplication;
import org.springframework.core.env.MapPropertySource;
import org.springframework.core.env.StandardEnvironment;

class RuntimeEnvironmentPostProcessorTest {

    @Test
    void workerModeTurnsTheWebServerOff() {
        StandardEnvironment environment =
                buildEnvironment(Map.of("RUN_MODE", "worker", "LOG_LEVEL", "debug", "KAFKA_BROKERS", "redpanda:9092"));

        assertThat(environment.getProperty("spring.main.web-application-type")).isEqualTo("none");
        assertThat(environment.getProperty(RuntimeEnvironmentPostProcessor.WORKER_ENABLED))
                .isEqualTo("true");
        assertThat(environment.getProperty(RuntimeEnvironmentPostProcessor.API_ENABLED))
                .isEqualTo("false");
        assertThat(environment.getProperty("logging.level.root")).isEqualTo("debug");
        assertThat(environment.getProperty("kumi.events.brokers")).isEqualTo("redpanda:9092");
    }

    @Test
    void apiModeMapsTheAddressAndShutdown() {
        StandardEnvironment environment =
                buildEnvironment(Map.of("RUN_MODE", "api", "HTTP_ADDR", "127.0.0.1:9090", "SHUTDOWN_TIMEOUT", "10s"));

        assertThat(environment.getProperty("server.port")).isEqualTo("9090");
        assertThat(environment.getProperty("server.address")).isEqualTo("127.0.0.1");
        assertThat(environment.getProperty("server.shutdown")).isEqualTo("graceful");
        assertThat(environment.getProperty("spring.lifecycle.timeout-per-shutdown-phase"))
                .isEqualTo("PT10S");
        assertThat(environment.getProperty(RuntimeEnvironmentPostProcessor.WORKER_ENABLED))
                .isEqualTo("false");
        assertThat(environment.containsProperty("spring.main.web-application-type"))
                .isFalse();
    }

    @Test
    void otlpEndpointEnablesTraceExport() {
        StandardEnvironment environment = buildEnvironment(
                Map.of("OTEL_EXPORTER_OTLP_ENDPOINT", "http://otel:4318/", "OTEL_SERVICE_NAME", "kagi"));

        assertThat(environment.getProperty("management.tracing.export.enabled")).isEqualTo("true");
        assertThat(environment.getProperty("management.opentelemetry.tracing.export.otlp.endpoint"))
                .isEqualTo("http://otel:4318/v1/traces");
        assertThat(environment.getProperty("spring.application.name")).isEqualTo("kagi");
        assertThat(environment.getProperty("server.address")).isNull();
    }

    @Test
    void otelDisabledKeepsTheExportOff() {
        StandardEnvironment environment = buildEnvironment(
                Map.of("OTEL_EXPORTER_OTLP_ENDPOINT", "http://otel:4318", "OTEL_SDK_DISABLED", "true"));

        assertThat(environment.getProperty("management.tracing.export.enabled")).isEqualTo("false");
    }

    private static StandardEnvironment buildEnvironment(Map<String, Object> values) {
        StandardEnvironment environment = new StandardEnvironment();
        environment.getPropertySources().addFirst(new MapPropertySource("test", values));
        RuntimeEnvironmentPostProcessor processor = new RuntimeEnvironmentPostProcessor();
        processor.postProcessEnvironment(environment, new SpringApplication());
        assertThat(processor.getOrder()).isPositive();
        return environment;
    }
}
