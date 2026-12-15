package tech.kumi.auth.entity;

import tech.kumi.auth.exception.AuthConfigException;

public enum AuthProfileEnum {
    KUMI,
    EXTERNAL;

    public static AuthProfileEnum parseProfile(String value) {
        return switch (value == null || value.isEmpty() ? "kumi" : value) {
            case "kumi" -> KUMI;
            case "external" -> EXTERNAL;
            default ->
                throw new AuthConfigException("invalid AUTH_PROFILE \"" + value + "\", expected kumi or external");
        };
    }
}
