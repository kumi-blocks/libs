package tech.kumi.core.page;

import java.util.List;

public record Page<T>(List<T> items, boolean hasMore, String nextCursor) {

    public PageInfoDTO toInfo() {
        return PageInfoDTO.builder()
                .hasMore(hasMore)
                .nextCursor(hasMore ? nextCursor : null)
                .build();
    }
}
