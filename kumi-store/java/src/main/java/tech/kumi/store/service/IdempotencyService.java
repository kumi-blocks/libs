package tech.kumi.store.service;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.time.Duration;
import java.util.Arrays;
import java.util.Collection;
import java.util.HashMap;
import java.util.Map;
import java.util.Optional;
import java.util.function.Supplier;
import lombok.extern.slf4j.Slf4j;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.ErrorDefinition;
import tech.kumi.core.error.ErrorDefinitionMapper;
import tech.kumi.core.error.KumiException;
import tech.kumi.core.error.ProblemMapper;
import tech.kumi.store.entity.IdempotencyKey;
import tech.kumi.store.entity.IdempotentResult;
import tech.kumi.store.entity.StoredError;
import tech.kumi.store.entity.StoredResponse;
import tech.kumi.store.repository.IdempotencyRepository;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;
import tools.jackson.databind.SerializationFeature;
import tools.jackson.databind.json.JsonMapper;

@Slf4j
public class IdempotencyService {

    public static final Duration DEFAULT_RETENTION = Duration.ofDays(7);

    private static final JsonMapper JSON = JsonMapper.builder()
            .enable(SerializationFeature.ORDER_MAP_ENTRIES_BY_KEYS)
            .build();

    private final TenantTransactionService transactionService;
    private final IdempotencyRepository repository;
    private final Duration retention;
    private final Map<String, ErrorDefinition> knownErrors;

    public IdempotencyService(
            TenantTransactionService transactionService,
            IdempotencyRepository repository,
            Duration retention,
            Collection<ErrorDefinition> blockErrors) {
        this.transactionService = transactionService;
        this.repository = repository;
        this.retention = retention;
        Map<String, ErrorDefinition> errors = new HashMap<>();
        Arrays.stream(ErrorCode.values())
                .map(ErrorDefinitionMapper::toDefinition)
                .forEach(definition -> errors.put(definition.code(), definition));
        blockErrors.forEach(definition -> errors.put(definition.code(), definition));
        this.knownErrors = Map.copyOf(errors);
    }

    public IdempotencyKey buildKey(String operation, String hashVersion, String key, Object request) {
        if (key == null || key.isEmpty()) {
            throw new KumiException(ErrorCode.IDEMPOTENCY_KEY_REQUIRED, "");
        }
        byte[] canonical = JSON.writeValueAsBytes(request);
        MessageDigest digest = createDigest();
        digest.update(hashVersion.getBytes(StandardCharsets.UTF_8));
        digest.update(canonical);
        return new IdempotencyKey(operation, key, digest.digest());
    }

    public <T> IdempotentResult<T> callIdempotent(
            IdempotencyKey key, int successStatus, Class<T> type, Supplier<T> action) {
        return transactionService.callInTransaction(() -> executeOnce(key, successStatus, type, action));
    }

    public <T> IdempotentResult<T> executeOnce(
            IdempotencyKey key, int successStatus, Class<T> type, Supplier<T> action) {
        Tenant tenant = TenantContext.requireTenant();
        if (!repository.tryLockKey(tenant.id(), key)) {
            throw new KumiException(ErrorCode.IDEMPOTENCY_IN_PROGRESS, "");
        }
        Optional<StoredResponse> stored = repository.findResponse(tenant.id(), key);
        if (stored.isPresent()) {
            return replayResponse(key, successStatus, type, stored.get());
        }
        T value = null;
        KumiException refusal = null;
        try {
            value = transactionService.callInSavepoint(action);
        } catch (RuntimeException error) {
            refusal = findReplayableError(error);
            if (refusal == null) {
                throw error;
            }
        }
        repository.saveResponse(tenant.id(), key, buildStoredResponse(key, successStatus, value, refusal), retention);
        return new IdempotentResult<>(value, false, refusal);
    }

    private StoredResponse buildStoredResponse(
            IdempotencyKey key, int successStatus, Object value, KumiException refusal) {
        if (refusal == null) {
            return new StoredResponse(key.requestHash(), successStatus, JSON.writeValueAsBytes(value));
        }
        byte[] body = JSON.writeValueAsBytes(new StoredError(refusal.getCode(), refusal.getDetail()));
        return new StoredResponse(key.requestHash(), refusal.getDefinition().status(), body);
    }

    private <T> IdempotentResult<T> replayResponse(
            IdempotencyKey key, int successStatus, Class<T> type, StoredResponse stored) {
        if (!MessageDigest.isEqual(stored.requestHash(), key.requestHash())) {
            throw new KumiException(ErrorCode.IDEMPOTENCY_KEY_REUSED, "");
        }
        log.info(
                "[c=IdempotencyService][m=replayResponse] Replaying stored response - operation={}, status={}",
                key.operation(),
                stored.status());
        if (stored.status() == successStatus) {
            return new IdempotentResult<>(JSON.readValue(stored.body(), type), true, null);
        }
        StoredError error = JSON.readValue(stored.body(), StoredError.class);
        ErrorDefinition definition = knownErrors.get(error.code());
        if (definition == null) {
            throw new IllegalStateException("stored error has unknown code " + error.code());
        }
        return new IdempotentResult<>(null, true, new KumiException(definition, error.detail()));
    }

    private static KumiException findReplayableError(Throwable error) {
        KumiException kumi = ProblemMapper.findKumiException(error);
        if (kumi == null) {
            return null;
        }
        int status = kumi.getDefinition().status();
        boolean replayable = status >= 400
                && status < 500
                && !kumi.hasCode(ErrorCode.IDEMPOTENCY_IN_PROGRESS)
                && !kumi.hasCode(ErrorCode.CONFLICT);
        return replayable ? kumi : null;
    }

    private static MessageDigest createDigest() {
        try {
            return MessageDigest.getInstance("SHA-256");
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException("SHA-256 is not available", e);
        }
    }
}
