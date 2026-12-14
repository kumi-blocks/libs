package tech.kumi.tenancy.entity;

import tech.kumi.tenancy.exception.TenancyConfigException;

public enum TenancyModeEnum {
    SHARED,
    SINGLE;

    public static TenancyModeEnum parseMode(String value) {
        return switch (value == null || value.isEmpty() ? "shared" : value) {
            case "shared" -> SHARED;
            case "single" -> SINGLE;
            default ->
                throw new TenancyConfigException("invalid TENANCY_MODE \"" + value + "\", expected shared or single");
        };
    }
}
