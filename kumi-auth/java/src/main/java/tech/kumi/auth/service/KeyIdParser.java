package tech.kumi.auth.service;

import java.util.Optional;
import java.util.UUID;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

public abstract class KeyIdParser {

    public static final String VERSION_SEPARATOR = "-v";

    private static final UUID NIL = new UUID(0, 0);
    private static final Pattern KEY_ID_PATTERN = Pattern.compile(
            "^([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})" + VERSION_SEPARATOR + "[1-9][0-9]*$");

    private KeyIdParser() {}

    public static String buildKeyId(UUID tenantId, long version) {
        return tenantId + VERSION_SEPARATOR + version;
    }

    public static Optional<UUID> parseKeyIdTenant(String kid) {
        Matcher matcher = kid == null ? null : KEY_ID_PATTERN.matcher(kid);
        if (matcher == null || !matcher.matches()) {
            return Optional.empty();
        }
        UUID tenantId = UUID.fromString(matcher.group(1));
        return NIL.equals(tenantId) ? Optional.empty() : Optional.of(tenantId);
    }
}
