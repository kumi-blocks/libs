package tech.kumi.auth.service;

import java.util.regex.Pattern;

public abstract class PermissionParser {

    private static final Pattern PERMISSION_PATTERN = Pattern.compile("^[a-z][a-z0-9_]*(:[a-z][a-z0-9_]*)+$");

    private PermissionParser() {}

    public static boolean isValidPermission(String permission) {
        return permission != null && PERMISSION_PATTERN.matcher(permission).matches();
    }

    public static String parsePermission(String permission) {
        if (!isValidPermission(permission)) {
            throw new IllegalArgumentException(
                    "auth: invalid permission \"" + permission + "\", expected resource:action");
        }
        return permission;
    }
}
