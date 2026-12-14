package tech.kumi.core.id;

import java.security.SecureRandom;
import java.time.Clock;
import java.util.Random;
import java.util.UUID;

public class UuidV7Generator {

    private static final int MAX_COUNTER = 0x0FFF;

    private final Clock clock;
    private final Random random;
    private long lastMs;
    private int counter;

    public UuidV7Generator(Clock clock) {
        this(clock, new SecureRandom());
    }

    public UuidV7Generator(Clock clock, Random random) {
        this.clock = clock;
        this.random = random;
    }

    public synchronized UUID generate() {
        long nowMs = clock.millis();
        if (nowMs > lastMs) {
            byte[] seed = new byte[2];
            random.nextBytes(seed);
            lastMs = nowMs;
            counter = ((seed[0] & 0xFF) << 8 | (seed[1] & 0xFF)) & MAX_COUNTER;
        } else if (counter < MAX_COUNTER) {
            counter++;
        } else {
            lastMs++;
            counter = 0;
        }
        byte[] tail = new byte[8];
        random.nextBytes(tail);
        long msb = (lastMs << 16) | 0x7000L | counter;
        long lsb = 0L;
        for (byte b : tail) {
            lsb = (lsb << 8) | (b & 0xFF);
        }
        lsb = (lsb & 0x3FFFFFFFFFFFFFFFL) | 0x8000000000000000L;
        return new UUID(msb, lsb);
    }
}
