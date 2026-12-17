package tech.kumi.core.page;

public record PageRequest(int limit, Cursor after, String filterHash) {

    public int fetchLimit() {
        return limit + 1;
    }
}
