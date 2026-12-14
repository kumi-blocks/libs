package tech.kumi.store.entity;

import org.springframework.transaction.annotation.Isolation;

public record TransactionOptions(Isolation isolation, boolean readOnly, int maxAttempts) {

    public static final int DEFAULT_MAX_ATTEMPTS = 3;

    public TransactionOptions {
        maxAttempts = Math.max(maxAttempts, 1);
    }

    public static TransactionOptions defaults() {
        return new TransactionOptions(Isolation.READ_COMMITTED, false, DEFAULT_MAX_ATTEMPTS);
    }

    public TransactionOptions withIsolation(Isolation level) {
        return new TransactionOptions(level, readOnly, maxAttempts);
    }

    public TransactionOptions withReadOnly() {
        return new TransactionOptions(isolation, true, maxAttempts);
    }

    public TransactionOptions withMaxAttempts(int attempts) {
        return new TransactionOptions(isolation, readOnly, attempts);
    }
}
