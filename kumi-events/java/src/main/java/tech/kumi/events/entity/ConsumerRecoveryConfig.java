package tech.kumi.events.entity;

import java.time.Duration;
import lombok.Builder;

@Builder
public record ConsumerRecoveryConfig(
        Duration stallTimeout,
        Duration checkInterval,
        Duration initialBackoff,
        Duration maxBackoff,
        Duration closeTimeout) {

    public static final Duration DEFAULT_STALL_TIMEOUT = Duration.ofMinutes(2);
    public static final Duration MAX_CHECK_INTERVAL = Duration.ofSeconds(30);
    public static final Duration DEFAULT_INITIAL_BACKOFF = Duration.ofSeconds(5);
    public static final Duration DEFAULT_MAX_BACKOFF = Duration.ofSeconds(60);
    public static final Duration DEFAULT_CLOSE_TIMEOUT = Duration.ofSeconds(10);

    public ConsumerRecoveryConfig {
        stallTimeout = isPositive(stallTimeout) ? stallTimeout : DEFAULT_STALL_TIMEOUT;
        checkInterval = isPositive(checkInterval) ? checkInterval : defaultCheckInterval(stallTimeout);
        initialBackoff = isPositive(initialBackoff) ? initialBackoff : DEFAULT_INITIAL_BACKOFF;
        maxBackoff = isPositive(maxBackoff) ? maxBackoff : DEFAULT_MAX_BACKOFF;
        closeTimeout = isPositive(closeTimeout) ? closeTimeout : DEFAULT_CLOSE_TIMEOUT;
    }

    private static Duration defaultCheckInterval(Duration stallTimeout) {
        Duration quarter = stallTimeout.dividedBy(4);
        return quarter.compareTo(MAX_CHECK_INTERVAL) < 0 ? quarter : MAX_CHECK_INTERVAL;
    }

    private static boolean isPositive(Duration value) {
        return value != null && value.isPositive();
    }
}
