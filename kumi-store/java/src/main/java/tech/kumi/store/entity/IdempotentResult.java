package tech.kumi.store.entity;

import tech.kumi.core.error.KumiException;

public record IdempotentResult<T>(T value, boolean replayed, KumiException refusal) {

    public static final String REPLAYED_HEADER = "Idempotent-Replayed";

    public T readValue() {
        if (refusal == null) {
            return value;
        }
        throw replayed ? refusal.withHeader(REPLAYED_HEADER, "true") : refusal;
    }
}
