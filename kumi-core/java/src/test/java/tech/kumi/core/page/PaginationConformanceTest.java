package tech.kumi.core.page;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.catchThrowableOfType;

import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.stream.IntStream;
import org.junit.jupiter.api.Test;
import tech.kumi.core.error.KumiException;
import tech.kumi.core.support.ConformanceFile;

class PaginationConformanceTest {

    private static final ConformanceFile FILE = ConformanceFile.read("pagination.yaml");

    @Test
    void limitFollowsTheCases() {
        for (Map<String, Object> c : FILE.readCases("limit")) {
            String raw = (String) c.get("raw");
            if ((Boolean) c.get("ok")) {
                assertThat(CursorPagination.parseLimit(raw)).as(raw).isEqualTo(c.get("value"));
            } else {
                KumiException error = catchThrowableOfType(KumiException.class, () -> CursorPagination.parseLimit(raw));
                assertThat(error.getCode()).as(raw).isEqualTo("KUMI-0001");
                assertThat(error.getFields()).singleElement().satisfies(field -> {
                    assertThat(field.field()).isEqualTo("limit");
                    assertThat(field.code()).isEqualTo("KUMI-0010");
                });
            }
        }
    }

    @Test
    void filterHashFollowsTheCases() {
        for (Map<String, Object> c : FILE.readCases("filter_hash")) {
            assertThat(CursorPagination.hashFilters(readFilters(c)))
                    .as(c.toString())
                    .isEqualTo(c.get("hash"));
        }
    }

    @Test
    void cursorEncodeFollowsTheCases() {
        for (Map<String, Object> c : FILE.readCases("cursor_encode")) {
            Cursor cursor = new Cursor((String) c.get("key"), UUID.fromString((String) c.get("id")));
            String encoded = CursorPagination.encodeCursor(cursor, CursorPagination.hashFilters(readFilters(c)));
            assertThat(encoded).as((String) c.get("name")).isEqualTo(c.get("cursor"));
        }
    }

    @Test
    void cursorDecodeFollowsTheCases() {
        for (Map<String, Object> c : FILE.readCases("cursor_decode")) {
            String raw = (String) c.get("cursor");
            String hash = CursorPagination.hashFilters(readFilters(c));
            if ((Boolean) c.get("ok")) {
                Cursor cursor = CursorPagination.decodeCursor(raw, hash);
                assertThat(cursor)
                        .as((String) c.get("name"))
                        .isEqualTo(new Cursor((String) c.get("key"), UUID.fromString((String) c.get("id"))));
            } else {
                KumiException error =
                        catchThrowableOfType(KumiException.class, () -> CursorPagination.decodeCursor(raw, hash));
                assertThat(error.getCode()).as((String) c.get("name")).isEqualTo("KUMI-0011");
            }
        }
    }

    @Test
    void buildFollowsTheCases() {
        for (Map<String, Object> c : FILE.readCases("build")) {
            int rows = (Integer) c.get("rows");
            PageRequest request =
                    new PageRequest((Integer) c.get("limit"), null, CursorPagination.hashFilters(Map.of()));
            List<UUID> items = IntStream.range(0, rows)
                    .mapToObj(i -> UUID.fromString(String.format("01937e1a-7b20-7c10-8a5e-%012d", i)))
                    .toList();

            Page<UUID> page = CursorPagination.buildPage(items, request, id -> new Cursor("", id));

            assertThat(page.items()).as(c.toString()).hasSize((Integer) c.get("items"));
            assertThat(page.hasMore()).as(c.toString()).isEqualTo(c.get("has_more"));
            if (page.hasMore()) {
                assertThat(CursorPagination.decodeCursor(page.nextCursor(), request.filterHash())
                                .id())
                        .isEqualTo(page.items().getLast());
                assertThat(page.toInfo().nextCursor()).isEqualTo(page.nextCursor());
            } else {
                assertThat(page.toInfo().nextCursor()).isNull();
            }
        }
    }

    @Test
    void parseRequestReadsLimitCursorAndFilters() {
        Map<String, String> filters = Map.of("ledger_id", "01937e1a-7b20-7c10-8a5e-1f6a2b3c4d01");
        String hash = CursorPagination.hashFilters(filters);
        Cursor cursor = new Cursor("7", UUID.fromString("01937e1a-7b20-7c10-8a5e-1f6a2b3c4d03"));

        PageRequest request = CursorPagination.parseRequest("10", CursorPagination.encodeCursor(cursor, hash), filters);

        assertThat(request).isEqualTo(new PageRequest(10, cursor, hash));
        assertThat(request.fetchLimit()).isEqualTo(11);
        assertThat(CursorPagination.parseRequest(null, null, Map.of()).after()).isNull();
    }

    @SuppressWarnings("unchecked")
    private static Map<String, String> readFilters(Map<String, Object> c) {
        return (Map<String, String>) c.getOrDefault("filters", Map.of());
    }
}
