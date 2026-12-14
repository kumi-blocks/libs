package tech.kumi.core.error;

import tech.kumi.contracts.kumi.errors.ErrorCode;

public abstract class ErrorDefinitionMapper {

    private ErrorDefinitionMapper() {}

    public static ErrorDefinition toDefinition(ErrorCode code) {
        return new ErrorDefinition(code.code(), code.errorName(), code.status(), code.grpcCode(), code.title());
    }
}
