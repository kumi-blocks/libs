package tech.kumi.core.error;

import java.util.regex.Pattern;

public record ErrorDefinition(String code, String name, int status, int grpcCode, String title) {

    private static final Pattern CODE_PATTERN = Pattern.compile("^[A-Z][A-Z0-9]*-[0-9]{4}$");

    public ErrorDefinition {
        if (code == null || !CODE_PATTERN.matcher(code).matches()) {
            throw new IllegalArgumentException("invalid error code " + code + ", expected <PREFIX>-<NNNN>");
        }
    }

    public static boolean isValidCode(String code) {
        return code != null && CODE_PATTERN.matcher(code).matches();
    }
}
