package tech.kumi.core.page;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.Base64;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.TreeMap;
import java.util.UUID;
import java.util.function.Function;
import java.util.regex.Pattern;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.FieldError;
import tech.kumi.core.error.KumiException;
import tech.kumi.core.id.UuidParser;
import tools.jackson.databind.JsonNode;
import tools.jackson.databind.json.JsonMapper;
import tools.jackson.databind.node.ObjectNode;

public abstract class CursorPagination {

    public static final int DEFAULT_LIMIT = 50;
    public static final int MAX_LIMIT = 200;
    public static final int CURSOR_VERSION = 1;

    private static final Pattern LIMIT_PATTERN = Pattern.compile("^[1-9][0-9]{0,2}$");
    private static final Pattern BASE64URL_PATTERN = Pattern.compile("^[A-Za-z0-9_-]*$");
    private static final JsonMapper MAPPER = JsonMapper.builder().build();

    private CursorPagination() {}

    public static PageRequest parseRequest(String limitRaw, String cursorRaw, Map<String, String> filters) {
        int limit = parseLimit(limitRaw);
        String filterHash = hashFilters(filters);
        Cursor after = cursorRaw == null || cursorRaw.isEmpty() ? null : decodeCursor(cursorRaw, filterHash);
        return new PageRequest(limit, after, filterHash);
    }

    public static int parseLimit(String raw) {
        if (raw == null || raw.isEmpty()) {
            return DEFAULT_LIMIT;
        }
        if (!LIMIT_PATTERN.matcher(raw).matches() || Integer.parseInt(raw) > MAX_LIMIT) {
            throw new KumiException(ErrorCode.VALIDATION_FAILED, "invalid page limit")
                    .withFields(new FieldError(
                            "limit", ErrorCode.INVALID_FIELD.code(), "must be an integer between 1 and " + MAX_LIMIT));
        }
        return Integer.parseInt(raw);
    }

    public static String hashFilters(Map<String, String> filters) {
        StringBuilder canonical = new StringBuilder();
        new TreeMap<>(filters).forEach((key, value) -> {
            if (value != null && !value.isEmpty()) {
                appendLengthPrefixed(canonical, key);
                appendLengthPrefixed(canonical, value);
            }
        });
        byte[] sum = sha256(canonical.toString().getBytes(StandardCharsets.UTF_8));
        return HexFormat.of().formatHex(sum, 0, 8);
    }

    public static String encodeCursor(Cursor cursor, String filterHash) {
        ObjectNode node = MAPPER.createObjectNode();
        node.put("v", CURSOR_VERSION);
        node.put("k", cursor.key());
        node.put("id", cursor.id().toString());
        node.put("f", filterHash);
        byte[] raw = MAPPER.writeValueAsBytes(node);
        return Base64.getUrlEncoder().withoutPadding().encodeToString(raw);
    }

    public static Cursor decodeCursor(String raw, String filterHash) {
        return readCursor(raw, filterHash)
                .orElseThrow(
                        () -> new KumiException(ErrorCode.INVALID_CURSOR, "the cursor is not valid for this request"));
    }

    public static <T> Page<T> buildPage(List<T> items, PageRequest request, Function<T, Cursor> cursorOf) {
        if (items.size() <= request.limit()) {
            return new Page<>(List.copyOf(items), false, null);
        }
        List<T> page = List.copyOf(items.subList(0, request.limit()));
        String next = encodeCursor(cursorOf.apply(page.getLast()), request.filterHash());
        return new Page<>(page, true, next);
    }

    private static Optional<Cursor> readCursor(String raw, String filterHash) {
        if (!BASE64URL_PATTERN.matcher(raw).matches() || raw.length() % 4 == 1) {
            return Optional.empty();
        }
        try {
            JsonNode node = MAPPER.readTree(Base64.getUrlDecoder().decode(raw));
            if (!node.isObject()
                    || node.path("v").asInt(-1) != CURSOR_VERSION
                    || !filterHash.equals(node.path("f").asString(null))) {
                return Optional.empty();
            }
            Optional<UUID> id = UuidParser.parse(node.path("id").asString(""));
            return id.map(uuid -> new Cursor(node.path("k").asString(""), uuid));
        } catch (RuntimeException e) {
            return Optional.empty();
        }
    }

    private static void appendLengthPrefixed(StringBuilder target, String value) {
        target.append(value.getBytes(StandardCharsets.UTF_8).length).append(':').append(value);
    }

    private static byte[] sha256(byte[] input) {
        try {
            return MessageDigest.getInstance("SHA-256").digest(input);
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }
}
