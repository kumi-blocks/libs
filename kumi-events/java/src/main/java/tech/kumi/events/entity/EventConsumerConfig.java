package tech.kumi.events.entity;

import java.time.Duration;
import java.util.List;
import lombok.Builder;

@Builder
public record EventConsumerConfig(
        String name,
        List<String> topics,
        int maxAttempts,
        Duration initialBackoff,
        Duration maxBackoff,
        Duration stallTimeout) {

    public static final int DEFAULT_MAX_ATTEMPTS = 5;
    public static final Duration DEFAULT_INITIAL_BACKOFF = Duration.ofMillis(100);
    public static final Duration DEFAULT_MAX_BACKOFF = Duration.ofSeconds(5);

    public EventConsumerConfig {
        if (name == null || name.isEmpty() || topics == null || topics.isEmpty()) {
            throw new IllegalArgumentException("consumer: name and topics are required");
        }
        topics = List.copyOf(topics);
        maxAttempts = maxAttempts <= 0 ? DEFAULT_MAX_ATTEMPTS : maxAttempts;
        initialBackoff = isPositive(initialBackoff) ? initialBackoff : DEFAULT_INITIAL_BACKOFF;
        maxBackoff = isPositive(maxBackoff) ? maxBackoff : DEFAULT_MAX_BACKOFF;
    }

    private static boolean isPositive(Duration value) {
        return value != null && value.isPositive();
    }
}
