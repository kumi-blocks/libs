package tech.kumi.testkit.container;

import org.springframework.test.context.DynamicPropertyRegistry;
import org.testcontainers.postgresql.PostgreSQLContainer;

public abstract class PostgresTestContainer {

    public static final String IMAGE = "postgres:18.7-alpine";

    private static PostgreSQLContainer container;

    private PostgresTestContainer() {}

    public static synchronized PostgreSQLContainer startContainer() {
        if (container == null) {
            container = new PostgreSQLContainer(IMAGE)
                    .withDatabaseName("kumi")
                    .withUsername("kumi")
                    .withPassword("kumi");
            container.start();
        }
        return container;
    }

    public static void registerDataSource(DynamicPropertyRegistry registry) {
        PostgreSQLContainer postgres = startContainer();
        registry.add("spring.datasource.url", postgres::getJdbcUrl);
        registry.add("spring.datasource.username", postgres::getUsername);
        registry.add("spring.datasource.password", postgres::getPassword);
    }
}
