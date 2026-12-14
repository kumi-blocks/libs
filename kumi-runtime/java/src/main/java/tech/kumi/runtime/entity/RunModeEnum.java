package tech.kumi.runtime.entity;

public enum RunModeEnum {
    API,
    WORKER,
    ALL;

    public static RunModeEnum parseMode(String value) {
        return switch (value == null || value.isEmpty() ? "all" : value) {
            case "api" -> API;
            case "worker" -> WORKER;
            case "all" -> ALL;
            default ->
                throw new IllegalStateException(
                        "runmode: invalid RUN_MODE \"" + value + "\", expected api, worker or all");
        };
    }

    public boolean runsApi() {
        return this == API || this == ALL;
    }

    public boolean runsWorker() {
        return this == WORKER || this == ALL;
    }
}
