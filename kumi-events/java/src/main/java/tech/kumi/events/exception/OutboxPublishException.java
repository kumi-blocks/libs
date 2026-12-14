package tech.kumi.events.exception;

import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;

public class OutboxPublishException extends KumiException {

    public OutboxPublishException(String detail) {
        super(ErrorCode.UNAVAILABLE, detail);
    }
}
