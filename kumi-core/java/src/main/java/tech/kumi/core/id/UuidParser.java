package tech.kumi.core.id;

import java.util.HexFormat;
import java.util.Optional;
import java.util.UUID;

public abstract class UuidParser {

    private UuidParser() {}

    public static Optional<UUID> parse(String value) {
        if (value == null
                || value.length() != 36
                || value.charAt(8) != '-'
                || value.charAt(13) != '-'
                || value.charAt(18) != '-'
                || value.charAt(23) != '-') {
            return Optional.empty();
        }
        String compact = value.substring(0, 8)
                + value.substring(9, 13)
                + value.substring(14, 18)
                + value.substring(19, 23)
                + value.substring(24);
        for (int i = 0; i < compact.length(); i++) {
            if (Character.digit(compact.charAt(i), 16) < 0) {
                return Optional.empty();
            }
        }
        byte[] bytes = HexFormat.of().parseHex(compact.toLowerCase());
        long msb = 0;
        long lsb = 0;
        for (int i = 0; i < 8; i++) {
            msb = (msb << 8) | (bytes[i] & 0xFF);
            lsb = (lsb << 8) | (bytes[i + 8] & 0xFF);
        }
        return Optional.of(new UUID(msb, lsb));
    }

    public static Optional<UUID> parseV7(String value) {
        return parse(value).filter(uuid -> uuid.version() == 7 && uuid.variant() == 2);
    }
}
