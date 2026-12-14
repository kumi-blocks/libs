package tech.kumi.store.repository;

import java.time.Duration;
import java.util.List;
import java.util.Optional;
import java.util.UUID;
import javax.sql.DataSource;
import lombok.extern.slf4j.Slf4j;
import org.springframework.jdbc.core.JdbcTemplate;
import tech.kumi.store.entity.IdempotencyKey;
import tech.kumi.store.entity.StoredResponse;

@Slf4j
public class IdempotencyRepository {

    private static final String TRY_LOCK_KEY =
            "SELECT pg_try_advisory_xact_lock(hashtextextended(? || ' ' || ? || ' ' || ?, 0))";

    private static final String SELECT_KEY = """
            SELECT request_hash, response_status, response_body
            FROM idempotency_keys
            WHERE tenant_id = ? AND operation = ? AND key = ? AND expires_at > now() AND response_status IS NOT NULL""";

    private static final String UPSERT_KEY = """
            INSERT INTO idempotency_keys
                (tenant_id, operation, key, request_hash, response_status, response_body, created_at, expires_at)
            VALUES (?, ?, ?, ?, ?, ?, now(), now() + make_interval(secs => ?))
            ON CONFLICT (tenant_id, operation, key) DO UPDATE
            SET request_hash = EXCLUDED.request_hash,
                response_status = EXCLUDED.response_status,
                response_body = EXCLUDED.response_body,
                created_at = EXCLUDED.created_at,
                expires_at = EXCLUDED.expires_at""";

    private final JdbcTemplate jdbcTemplate;

    public IdempotencyRepository(DataSource dataSource) {
        this.jdbcTemplate = new JdbcTemplate(dataSource);
    }

    public boolean tryLockKey(UUID tenantId, IdempotencyKey key) {
        return Boolean.TRUE.equals(jdbcTemplate.queryForObject(
                TRY_LOCK_KEY, Boolean.class, tenantId.toString(), key.operation(), key.key()));
    }

    public Optional<StoredResponse> findResponse(UUID tenantId, IdempotencyKey key) {
        List<StoredResponse> found = jdbcTemplate.query(
                SELECT_KEY,
                (row, rowNum) -> new StoredResponse(
                        row.getBytes("request_hash"), row.getInt("response_status"), row.getBytes("response_body")),
                tenantId,
                key.operation(),
                key.key());
        return found.stream().findFirst();
    }

    public void saveResponse(UUID tenantId, IdempotencyKey key, StoredResponse response, Duration retention) {
        jdbcTemplate.update(
                UPSERT_KEY,
                tenantId,
                key.operation(),
                key.key(),
                response.requestHash(),
                response.status(),
                response.body(),
                (double) retention.toSeconds());
        log.debug(
                "[c=IdempotencyRepository][m=saveResponse] Response stored - operation={}, status={}",
                key.operation(),
                response.status());
    }
}
