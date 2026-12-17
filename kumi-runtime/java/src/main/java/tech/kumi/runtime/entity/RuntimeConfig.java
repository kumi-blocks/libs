package tech.kumi.runtime.entity;

import java.net.InetSocketAddress;
import java.time.Duration;
import java.util.function.Function;
import org.springframework.boot.convert.DurationStyle;

public record RuntimeConfig(
        RunModeEnum runMode,
        String httpAddr,
        String adminAddr,
        String environment,
        Duration shutdownTimeout,
        Duration drainDelay,
        boolean otelDisabled) {

    public static final String RUN_MODE_KEY = "RUN_MODE";
    public static final String HTTP_ADDR_KEY = "HTTP_ADDR";
    public static final String ADMIN_ADDR_KEY = "ADMIN_ADDR";
    public static final String DEPLOYMENT_ENV_KEY = "DEPLOYMENT_ENV";
    public static final String SHUTDOWN_TIMEOUT_KEY = "SHUTDOWN_TIMEOUT";
    public static final String DRAIN_DELAY_KEY = "SHUTDOWN_DRAIN_DELAY";
    public static final String OTEL_DISABLED_KEY = "OTEL_SDK_DISABLED";

    public static RuntimeConfig readConfig(Function<String, String> lookup) {
        return new RuntimeConfig(
                RunModeEnum.parseMode(readText(lookup, RUN_MODE_KEY, "all")),
                readText(lookup, HTTP_ADDR_KEY, ":8080"),
                readText(lookup, ADMIN_ADDR_KEY, ":8081"),
                readText(lookup, DEPLOYMENT_ENV_KEY, "local"),
                DurationStyle.detectAndParse(readText(lookup, SHUTDOWN_TIMEOUT_KEY, "25s")),
                DurationStyle.detectAndParse(readText(lookup, DRAIN_DELAY_KEY, "3s")),
                Boolean.parseBoolean(readText(lookup, OTEL_DISABLED_KEY, "false")));
    }

    public static InetSocketAddress parseAddress(String addr) {
        int separator = addr.lastIndexOf(':');
        if (separator < 0) {
            throw new IllegalStateException("runtime: invalid address \"" + addr + "\", expected [host]:port");
        }
        String host = addr.substring(0, separator);
        int port = Integer.parseInt(addr.substring(separator + 1));
        return host.isEmpty() ? new InetSocketAddress(port) : new InetSocketAddress(host, port);
    }

    private static String readText(Function<String, String> lookup, String key, String fallback) {
        String value = lookup.apply(key);
        return value == null || value.isBlank() ? fallback : value.strip();
    }
}
