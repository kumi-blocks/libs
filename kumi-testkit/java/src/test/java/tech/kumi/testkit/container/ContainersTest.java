package tech.kumi.testkit.container;

import static org.assertj.core.api.Assertions.assertThat;

import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.ResultSet;
import java.util.HashMap;
import java.util.Map;
import java.util.Properties;
import java.util.function.Supplier;
import org.apache.kafka.clients.admin.Admin;
import org.apache.kafka.clients.admin.AdminClientConfig;
import org.junit.jupiter.api.Test;
import org.springframework.test.context.DynamicPropertyRegistry;
import org.testcontainers.postgresql.PostgreSQLContainer;

class ContainersTest {

    @Test
    void postgresIsSharedAndReachable() throws Exception {
        PostgreSQLContainer postgres = PostgresTestContainer.startContainer();
        Map<String, Supplier<Object>> properties = new HashMap<>();
        DynamicPropertyRegistry registry = properties::put;

        PostgresTestContainer.registerDataSource(registry);

        assertThat(PostgresTestContainer.startContainer()).isSameAs(postgres);
        assertThat(properties.get("spring.datasource.url").get()).isEqualTo(postgres.getJdbcUrl());
        try (Connection connection = DriverManager.getConnection(postgres.getJdbcUrl(), "kumi", "kumi");
                ResultSet result = connection.createStatement().executeQuery("SHOW server_version")) {
            result.next();
            assertThat(result.getString(1)).startsWith("18.");
        }
    }

    @Test
    void redpandaAnswersAdminRequests() throws Exception {
        Map<String, Supplier<Object>> properties = new HashMap<>();
        DynamicPropertyRegistry registry = properties::put;

        RedpandaTestContainer.registerKafka(registry);

        Properties config = new Properties();
        config.put(AdminClientConfig.BOOTSTRAP_SERVERS_CONFIG, RedpandaTestContainer.readBootstrapServers());
        try (Admin admin = Admin.create(config)) {
            assertThat(admin.describeCluster().nodes().get()).isNotEmpty();
        }
        assertThat(properties.get("KAFKA_BROKERS").get()).isEqualTo(RedpandaTestContainer.readBootstrapServers());
    }
}
