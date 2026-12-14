package tech.kumi.store.support;

import com.zaxxer.hikari.HikariConfig;
import com.zaxxer.hikari.HikariDataSource;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.sql.Connection;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.ArrayList;
import java.util.List;
import java.util.UUID;
import javax.sql.DataSource;
import org.testcontainers.postgresql.PostgreSQLContainer;
import tech.kumi.tenancy.entity.Tenant;

public final class PostgresTestDatabase {

    public static final String IMAGE = "postgres:18.7-alpine";
    public static final String APP_ROLE = "kumi_app";
    public static final String SHARED_SCHEMA = "shared";
    public static final String SCHEMA_ONE = "tenant_one";
    public static final String SCHEMA_TWO = "tenant_two";

    private static final String APP_PASSWORD = "kumi_app_test";
    private static final String ACCOUNT_DDL = """
            CREATE TABLE account (id uuid PRIMARY KEY, tenant_id uuid NOT NULL, name text NOT NULL);
            ALTER TABLE account ENABLE ROW LEVEL SECURITY;
            ALTER TABLE account FORCE ROW LEVEL SECURITY;
            CREATE POLICY account_tenant ON account
                USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
                WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);""";

    private static PostgresTestDatabase instance;

    private final PostgreSQLContainer container;
    private final HikariDataSource appDataSource;

    private PostgresTestDatabase() {
        container = new PostgreSQLContainer(IMAGE);
        container.start();
        executeAdmin("CREATE ROLE " + APP_ROLE + " LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD '" + APP_PASSWORD + "'");
        List<String> ddl = List.of(
                readResource("kumi/store/outbox/schema.sql"),
                readResource("kumi/store/idempotency/schema.sql"),
                ACCOUNT_DDL);
        createTenantSchemas(List.of(SHARED_SCHEMA, SCHEMA_ONE, SCHEMA_TWO), ddl);
        appDataSource = createAppDataSource(10);
    }

    public static synchronized PostgresTestDatabase startDatabase() {
        if (instance == null) {
            instance = new PostgresTestDatabase();
        }
        return instance;
    }

    public DataSource getAppDataSource() {
        return appDataSource;
    }

    public HikariDataSource createAppDataSource(int maxConnections) {
        HikariConfig config = new HikariConfig();
        config.setJdbcUrl(container.getJdbcUrl());
        config.setUsername(APP_ROLE);
        config.setPassword(APP_PASSWORD);
        config.setMaximumPoolSize(maxConnections);
        return new HikariDataSource(config);
    }

    public String getJdbcUrl() {
        return container.getJdbcUrl();
    }

    public String getAppUser() {
        return APP_ROLE;
    }

    public String getAppPassword() {
        return APP_PASSWORD;
    }

    public void createTenantSchemas(List<String> schemas, List<String> ddl) {
        List<String> statements = new ArrayList<>();
        for (String schema : schemas) {
            statements.add("CREATE SCHEMA \"" + schema + "\"");
            statements.add("SET search_path TO \"" + schema + "\"");
            statements.addAll(ddl);
            statements.add("GRANT USAGE ON SCHEMA \"" + schema + "\" TO " + APP_ROLE);
            statements.add(
                    "GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA \"" + schema + "\" TO " + APP_ROLE);
            statements.add("RESET search_path");
        }
        executeAdmin(statements.toArray(String[]::new));
    }

    public void executeAdmin(String... statements) {
        try (Connection connection = container.createConnection("");
                Statement statement = connection.createStatement()) {
            for (String sql : statements) {
                statement.execute(sql);
            }
        } catch (SQLException e) {
            throw new IllegalStateException("admin statement failed", e);
        }
    }

    public static Tenant newTenant(String schema) {
        return new Tenant(UUID.randomUUID(), schema);
    }

    public static String readResource(String path) {
        try (InputStream in = PostgresTestDatabase.class.getClassLoader().getResourceAsStream(path)) {
            if (in == null) {
                throw new IllegalStateException("missing resource " + path);
            }
            return new String(in.readAllBytes(), StandardCharsets.UTF_8);
        } catch (IOException e) {
            throw new IllegalStateException("read resource " + path, e);
        }
    }
}
