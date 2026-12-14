package tech.kumi.events.exception;

import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;

public class InvalidCloudEventException extends KumiException {

    public InvalidCloudEventException(String detail) {
        super(ErrorCode.INTERNAL_ERROR, detail);
    }
}
