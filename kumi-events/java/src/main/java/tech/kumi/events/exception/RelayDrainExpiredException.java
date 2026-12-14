package tech.kumi.events.exception;

import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;

public class RelayDrainExpiredException extends KumiException {

    public RelayDrainExpiredException(String detail) {
        super(ErrorCode.UNAVAILABLE, detail);
    }
}
