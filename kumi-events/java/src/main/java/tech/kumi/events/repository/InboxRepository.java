package tech.kumi.events.repository;

import java.util.UUID;
import javax.sql.DataSource;
import org.springframework.jdbc.core.JdbcTemplate;

public class InboxRepository {

    private static final String INSERT_EVENT = """
            INSERT INTO inbox (tenant_id, consumer, event_id)
            VALUES (current_setting('kumi.tenant_id')::uuid, ?, ?)
            ON CONFLICT DO NOTHING""";

    private final JdbcTemplate jdbcTemplate;

    public InboxRepository(DataSource dataSource) {
        this.jdbcTemplate = new JdbcTemplate(dataSource);
    }

    public boolean insertEvent(String consumer, UUID eventId) {
        return jdbcTemplate.update(INSERT_EVENT, consumer, eventId) > 0;
    }
}
