package tech.kumi.store.service;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.mockito.Mockito.mock;

import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;
import tech.kumi.store.entity.IdempotencyKey;
import tech.kumi.store.repository.IdempotencyRepository;

class IdempotencyServiceTest {

    private static final String OPERATION = "POST /v1/transactions";
    private static final String VERSION = "kura.create_transaction.v1\n";

    private final IdempotencyService service = new IdempotencyService(
            mock(TenantTransactionService.class),
            mock(IdempotencyRepository.class),
            IdempotencyService.DEFAULT_RETENTION,
            List.of());

    @Test
    void missingKeyIsRejected() {
        for (String key : new String[] {null, ""}) {
            assertThatThrownBy(() -> service.buildKey(OPERATION, VERSION, key, Map.of()))
                    .isInstanceOfSatisfying(
                            KumiException.class,
                            error -> assertThat(error.hasCode(ErrorCode.IDEMPOTENCY_KEY_REQUIRED))
                                    .isTrue());
        }
    }

    @Test
    void hashIgnoresMapKeyOrderButNotValuesOrVersion() {
        Map<String, Object> ordered = new LinkedHashMap<>();
        ordered.put("a", 1);
        ordered.put("b", List.of("x", "y"));
        Map<String, Object> reversed = new LinkedHashMap<>();
        reversed.put("b", List.of("x", "y"));
        reversed.put("a", 1);

        IdempotencyKey first = service.buildKey(OPERATION, VERSION, "k", ordered);
        IdempotencyKey second = service.buildKey(OPERATION, VERSION, "k", reversed);

        assertThat(first.requestHash()).hasSize(32).isEqualTo(second.requestHash());
        assertThat(service.buildKey(OPERATION, VERSION, "k", Map.of("a", 1, "b", List.of("y", "x")))
                        .requestHash())
                .isNotEqualTo(first.requestHash());
        assertThat(service.buildKey(OPERATION, "kura.create_transaction.v2\n", "k", ordered)
                        .requestHash())
                .isNotEqualTo(first.requestHash());
    }
}
