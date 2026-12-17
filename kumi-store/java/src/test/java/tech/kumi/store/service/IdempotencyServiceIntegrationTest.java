package tech.kumi.store.service;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.ErrorDefinition;
import tech.kumi.core.error.KumiException;
import tech.kumi.store.entity.IdempotencyKey;
import tech.kumi.store.entity.IdempotentResult;
import tech.kumi.store.repository.IdempotencyRepository;
import tech.kumi.store.support.PostgresTestDatabase;
import tech.kumi.store.support.StoreFixture;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;

class IdempotencyServiceIntegrationTest extends StoreFixture {

    private static final String OPERATION = "POST /v1/accounts";
    private static final String VERSION = "test.create_account.v1\n";
    private static final ErrorDefinition INSUFFICIENT_FUNDS =
            new ErrorDefinition("KURA-0001", "insufficient_funds", 422, 9, "Insufficient funds");

    private final IdempotencyService service = new IdempotencyService(
            transactions,
            new IdempotencyRepository(dataSource),
            IdempotencyService.DEFAULT_RETENTION,
            List.of(INSUFFICIENT_FUNDS));
    private final Tenant tenant = PostgresTestDatabase.newTenant(PostgresTestDatabase.SHARED_SCHEMA);

    record Account(UUID id, String name) {}

    private IdempotentResult<Account> createAccount(String key, String name, AtomicInteger runs) {
        IdempotencyKey idempotencyKey = service.buildKey(OPERATION, VERSION, key, Map.of("name", name));
        return TenantContext.callWithTenant(
                tenant,
                () -> service.callIdempotent(idempotencyKey, 201, Account.class, () -> {
                    runs.incrementAndGet();
                    UUID id = UUID.randomUUID();
                    insertAccount(tenant.id(), id);
                    return new Account(id, name);
                }));
    }

    @Test
    void sameRequestIsReplayedWithoutRunningAgain() {
        AtomicInteger runs = new AtomicInteger();
        IdempotentResult<Account> first = createAccount("k-1", "main", runs);
        IdempotentResult<Account> second = createAccount("k-1", "main", runs);

        assertThat(first.replayed()).isFalse();
        assertThat(second.replayed()).isTrue();
        assertThat(second.readValue()).isEqualTo(first.readValue());
        assertThat(runs).hasValue(1);
        assertThat(countRows(tenant, "account")).isEqualTo(1);
        Map<String, Object> row = TenantContext.callWithTenant(
                tenant,
                () -> transactions.callInTransaction(
                        () -> jdbc.queryForMap(
                                "SELECT response_status, expires_at - created_at = interval '7 days' AS week FROM idempotency_keys WHERE key = 'k-1'")));
        assertThat(row).containsEntry("response_status", 201).containsEntry("week", true);
    }

    @Test
    void keyReusedWithAnotherBodyIsRejected() {
        AtomicInteger runs = new AtomicInteger();
        createAccount("k-2", "main", runs);
        assertThatThrownBy(() -> createAccount("k-2", "other", runs))
                .isInstanceOfSatisfying(
                        KumiException.class,
                        error -> assertThat(error.hasCode(ErrorCode.IDEMPOTENCY_KEY_REUSED))
                                .isTrue());
        assertThat(runs).hasValue(1);
    }

    @Test
    void keyHeldByAnotherTransactionIsInProgress() throws Exception {
        IdempotencyKey key = service.buildKey(OPERATION, VERSION, "k-3", Map.of());
        CountDownLatch holding = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        CompletableFuture<IdempotentResult<String>> first =
                CompletableFuture.supplyAsync(() -> TenantContext.callWithTenant(
                        tenant,
                        () -> service.callIdempotent(key, 201, String.class, () -> {
                            holding.countDown();
                            awaitLatch(release);
                            return "done";
                        })));
        assertThat(holding.await(10, TimeUnit.SECONDS)).isTrue();

        assertThatThrownBy(() -> TenantContext.callWithTenant(
                        tenant, () -> service.callIdempotent(key, 201, String.class, () -> "x")))
                .isInstanceOfSatisfying(
                        KumiException.class,
                        error -> assertThat(error.hasCode(ErrorCode.IDEMPOTENCY_IN_PROGRESS))
                                .isTrue());
        release.countDown();
        assertThat(first.get(10, TimeUnit.SECONDS).readValue()).isEqualTo("done");
        assertThat(TenantContext.callWithTenant(tenant, () -> service.callIdempotent(key, 201, String.class, () -> "x"))
                        .replayed())
                .isTrue();
    }

    @Test
    void businessErrorIsStoredAndReplayedWhileItsWritesAreUndone() {
        AtomicInteger runs = new AtomicInteger();
        IdempotencyKey key = service.buildKey(OPERATION, VERSION, "k-4", Map.of());
        for (int call = 0; call < 2; call++) {
            IdempotentResult<String> result = TenantContext.callWithTenant(
                    tenant,
                    () -> service.callIdempotent(key, 201, String.class, () -> {
                        runs.incrementAndGet();
                        insertAccount(tenant.id(), UUID.randomUUID());
                        throw new KumiException(INSUFFICIENT_FUNDS, "balance too low");
                    }));
            boolean replay = call == 1;
            assertThat(result.replayed()).isEqualTo(replay);
            assertThatThrownBy(result::readValue).isInstanceOfSatisfying(KumiException.class, error -> {
                assertThat(error.getCode()).isEqualTo("KURA-0001");
                assertThat(error.getDetail()).isEqualTo("balance too low");
                assertThat(error.getHeaders())
                        .isEqualTo(replay ? Map.of(IdempotentResult.REPLAYED_HEADER, "true") : Map.of());
            });
        }
        assertThat(runs).hasValue(1);
        assertThat(countRows(tenant, "account")).isZero();
    }

    @Test
    void serverErrorsAndConflictsAreNotStored() {
        AtomicInteger runs = new AtomicInteger();
        IdempotencyKey key = service.buildKey(OPERATION, VERSION, "k-5", Map.of());
        for (RuntimeException failure : List.of(
                new KumiException(ErrorCode.CONFLICT, "external_id used"),
                new KumiException(ErrorCode.UNAVAILABLE, ""),
                new IllegalStateException("boom"))) {
            assertThatThrownBy(() -> TenantContext.callWithTenant(
                            tenant,
                            () -> service.callIdempotent(key, 201, String.class, () -> {
                                runs.incrementAndGet();
                                throw failure;
                            })))
                    .isSameAs(failure);
        }
        assertThat(runs).hasValue(3);
        assertThat(countRows(tenant, "idempotency_keys")).isZero();
    }

    @Test
    void expiredRecordIsIgnoredAndOverwritten() {
        AtomicInteger runs = new AtomicInteger();
        createAccount("k-6", "main", runs);
        TenantContext.runWithTenant(
                tenant,
                () -> transactions.runInTransaction(() -> jdbc.update(
                        "UPDATE idempotency_keys SET expires_at = now() - interval '1 second' WHERE key = 'k-6'")));

        IdempotentResult<Account> again = createAccount("k-6", "other", runs);

        assertThat(again.replayed()).isFalse();
        assertThat(runs).hasValue(2);
        assertThat(createAccount("k-6", "other", runs).replayed()).isTrue();
    }

    @Test
    void storedErrorWithAnUnknownCodeFails() {
        IdempotencyService unaware = new IdempotencyService(
                transactions, new IdempotencyRepository(dataSource), IdempotencyService.DEFAULT_RETENTION, List.of());
        IdempotencyKey key = service.buildKey(OPERATION, VERSION, "k-7", Map.of());
        TenantContext.runWithTenant(
                tenant,
                () -> service.callIdempotent(key, 201, String.class, () -> {
                    throw new KumiException(INSUFFICIENT_FUNDS, "");
                }));
        assertThatThrownBy(() -> TenantContext.callWithTenant(
                        tenant, () -> unaware.callIdempotent(key, 201, String.class, () -> "x")))
                .isInstanceOf(IllegalStateException.class);
    }

    private static void awaitLatch(CountDownLatch latch) {
        try {
            latch.await(10, TimeUnit.SECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }
}
