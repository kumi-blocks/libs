package tech.kumi.store.service;

import java.sql.SQLException;
import java.sql.Savepoint;
import java.util.List;
import java.util.Set;
import java.util.concurrent.ThreadLocalRandom;
import java.util.function.Supplier;
import javax.sql.DataSource;
import lombok.extern.slf4j.Slf4j;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.jdbc.datasource.ConnectionHolder;
import org.springframework.jdbc.support.JdbcTransactionManager;
import org.springframework.transaction.CannotCreateTransactionException;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.TransactionDefinition;
import org.springframework.transaction.TransactionSystemException;
import org.springframework.transaction.support.TransactionSynchronizationManager;
import org.springframework.transaction.support.TransactionTemplate;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;
import tech.kumi.store.entity.TransactionOptions;
import tech.kumi.store.mapper.SearchPathMapper;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;

@Slf4j
public class TenantTransactionService {

    private static final String SET_TENANT_SCOPE =
            "SELECT set_config('kumi.tenant_id', ?, true), set_config('search_path', ?, true)";
    private static final Set<String> RETRYABLE_STATES = Set.of("40001", "40P01");
    private static final long RETRY_BASE_DELAY_MILLIS = 5;

    private final PlatformTransactionManager transactionManager;
    private final DataSource dataSource;
    private final JdbcTemplate jdbcTemplate;
    private final List<String> schemaSuffixes;

    public TenantTransactionService(DataSource dataSource, List<String> schemaSuffixes) {
        this(buildJdbcTransactionManager(dataSource), dataSource, schemaSuffixes);
    }

    public TenantTransactionService(
            PlatformTransactionManager transactionManager, DataSource dataSource, List<String> schemaSuffixes) {
        this.transactionManager = transactionManager;
        this.dataSource = dataSource;
        this.jdbcTemplate = new JdbcTemplate(dataSource);
        this.schemaSuffixes = List.copyOf(schemaSuffixes);
    }

    public static JdbcTransactionManager buildJdbcTransactionManager(DataSource dataSource) {
        JdbcTransactionManager manager = new JdbcTransactionManager(dataSource);
        manager.setEnforceReadOnly(true);
        return manager;
    }

    public void runInTransaction(Runnable action) {
        runInTransaction(TransactionOptions.defaults(), action);
    }

    public void runInTransaction(TransactionOptions options, Runnable action) {
        callInTransaction(options, () -> {
            action.run();
            return null;
        });
    }

    public <T> T callInTransaction(Supplier<T> action) {
        return callInTransaction(TransactionOptions.defaults(), action);
    }

    public <T> T callInTransaction(TransactionOptions options, Supplier<T> action) {
        Tenant tenant = TenantContext.requireTenant();
        String searchPath = SearchPathMapper.toSearchPath(tenant.schema(), schemaSuffixes);
        TransactionTemplate template = buildTemplate(options);
        for (int attempt = 1; ; attempt++) {
            try {
                return template.execute(status -> {
                    jdbcTemplate.query(SET_TENANT_SCOPE, row -> {}, tenant.id().toString(), searchPath);
                    return action.get();
                });
            } catch (RuntimeException error) {
                if (!isRetryable(error)) {
                    throw error;
                }
                if (attempt >= options.maxAttempts()) {
                    throw new KumiException(ErrorCode.CONFLICT, "transaction aborted by concurrent updates", error);
                }
                log.warn(
                        "[c=TenantTransactionService][m=callInTransaction] Retrying transaction - attempt={}, sqlState={}",
                        attempt,
                        findSqlState(error));
                waitBackoff(attempt, error);
            }
        }
    }

    public <T> T callInSavepoint(Supplier<T> action) {
        if (!TransactionSynchronizationManager.isActualTransactionActive()) {
            throw new IllegalStateException("store: savepoint requires an active tenant transaction");
        }
        ConnectionHolder holder = (ConnectionHolder) TransactionSynchronizationManager.getResource(dataSource);
        if (holder == null) {
            throw new IllegalStateException("store: savepoint requires a connection bound to the tenant transaction");
        }
        Savepoint savepoint = createSavepoint(holder);
        T result;
        try {
            result = action.get();
        } catch (RuntimeException | Error error) {
            rollbackToSavepoint(holder, savepoint, error);
            throw error;
        }
        releaseSavepoint(holder, savepoint);
        return result;
    }

    private static Savepoint createSavepoint(ConnectionHolder holder) {
        try {
            return holder.createSavepoint();
        } catch (SQLException e) {
            throw new CannotCreateTransactionException("store: could not create savepoint", e);
        }
    }

    private static void rollbackToSavepoint(ConnectionHolder holder, Savepoint savepoint, Throwable cause) {
        try {
            holder.getConnection().rollback(savepoint);
            holder.getConnection().releaseSavepoint(savepoint);
        } catch (SQLException e) {
            cause.addSuppressed(e);
            throw new TransactionSystemException("store: could not roll back to savepoint", e);
        }
    }

    private static void releaseSavepoint(ConnectionHolder holder, Savepoint savepoint) {
        try {
            holder.getConnection().releaseSavepoint(savepoint);
        } catch (SQLException e) {
            throw new TransactionSystemException("store: could not release savepoint", e);
        }
    }

    private TransactionTemplate buildTemplate(TransactionOptions options) {
        TransactionTemplate template = new TransactionTemplate(transactionManager);
        template.setPropagationBehavior(TransactionDefinition.PROPAGATION_REQUIRES_NEW);
        template.setIsolationLevel(options.isolation().value());
        template.setReadOnly(options.readOnly());
        return template;
    }

    static boolean isRetryable(Throwable error) {
        String state = findSqlState(error);
        return state != null && RETRYABLE_STATES.contains(state);
    }

    private static String findSqlState(Throwable error) {
        for (Throwable current = error; current != null; current = current.getCause()) {
            if (current instanceof SQLException sql && sql.getSQLState() != null) {
                return sql.getSQLState();
            }
        }
        return null;
    }

    private static void waitBackoff(int attempt, RuntimeException cause) {
        long ceiling = RETRY_BASE_DELAY_MILLIS << Math.min(attempt, 6);
        long delay = ceiling / 2 + ThreadLocalRandom.current().nextLong(ceiling / 2);
        try {
            Thread.sleep(delay);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            cause.addSuppressed(e);
            throw cause;
        }
    }
}
