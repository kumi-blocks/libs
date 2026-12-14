package tech.kumi.store.exception;

import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;

public class InvalidOutboxMessageException extends KumiException {

    public InvalidOutboxMessageException(String detail) {
        super(ErrorCode.INTERNAL_ERROR, "outbox: invalid message: " + detail);
    }
}
