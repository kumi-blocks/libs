package tech.kumi.events.repository;

import javax.sql.DataSource;
import org.springframework.jdbc.core.JdbcTemplate;

public class OutboxLockRepository {

    private static final String TRY_LOCK_OUTBOX =
            "SELECT pg_try_advisory_xact_lock(hashtextextended('kumi.outbox.' || current_schema(), 0))";

    private final JdbcTemplate jdbcTemplate;

    public OutboxLockRepository(DataSource dataSource) {
        this.jdbcTemplate = new JdbcTemplate(dataSource);
    }

    public boolean tryLockOutbox() {
        return Boolean.TRUE.equals(jdbcTemplate.queryForObject(TRY_LOCK_OUTBOX, Boolean.class));
    }
}
