package tech.kumi.events.exception;

import java.util.Objects;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;

public class PermanentEventException extends KumiException {

    public PermanentEventException(Throwable cause) {
        super(ErrorCode.INTERNAL_ERROR, Objects.requireNonNullElse(cause.getMessage(), cause.toString()), cause);
    }
}
