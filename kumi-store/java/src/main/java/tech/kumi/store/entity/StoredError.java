package tech.kumi.store.entity;

import com.fasterxml.jackson.annotation.JsonInclude;

public record StoredError(
        String code,
        @JsonInclude(JsonInclude.Include.NON_EMPTY) String detail) {}
