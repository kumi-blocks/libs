package tech.kumi.store.exception;

import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;

public class OutboxMessageNotFoundException extends KumiException {

    public OutboxMessageNotFoundException(String detail) {
        super(ErrorCode.INTERNAL_ERROR, "outbox: message not found: " + detail);
    }
}
