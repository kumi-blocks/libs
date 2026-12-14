package tech.kumi.testkit.container;

import org.springframework.test.context.DynamicPropertyRegistry;
import org.testcontainers.redpanda.RedpandaContainer;

public abstract class RedpandaTestContainer {

    public static final String IMAGE = "redpandadata/redpanda:v26.3.2";

    private static RedpandaContainer container;

    private RedpandaTestContainer() {}

    public static synchronized RedpandaContainer startContainer() {
        if (container == null) {
            container = new RedpandaContainer(IMAGE);
            container.start();
        }
        return container;
    }

    public static String readBootstrapServers() {
        return startContainer().getBootstrapServers();
    }

    public static void registerKafka(DynamicPropertyRegistry registry) {
        String servers = readBootstrapServers();
        registry.add("KAFKA_BROKERS", () -> servers);
        registry.add("spring.kafka.bootstrap-servers", () -> servers);
    }
}
