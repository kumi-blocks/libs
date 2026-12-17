package tech.kumi.core.id;

import static org.assertj.core.api.Assertions.assertThat;

import java.time.Clock;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;
import java.util.Random;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import tech.kumi.core.support.ConformanceFile;

class UuidV7ConformanceTest {

    private static final ConformanceFile FILE = ConformanceFile.read("uuidv7.yaml");

    @Test
    void generateMatchesTheVectors() {
        for (Map<String, Object> c : FILE.readCases("generate")) {
            Clock clock = Clock.fixed(Instant.ofEpochMilli(((Number) c.get("unix_ms")).longValue()), ZoneOffset.UTC);
            byte[] random = HexFormat.of().parseHex((String) c.get("random_hex"));
            UuidV7Generator generator = new UuidV7Generator(clock, new ReplayRandom(random));

            assertThat(generator.generate()).as((String) c.get("name")).hasToString((String) c.get("expected"));
        }
    }

    @Test
    @SuppressWarnings("unchecked")
    void parseV7AcceptsOnlyVersion7() {
        Map<String, Object> parse = FILE.readSection("parse");
        for (String valid : (List<String>) parse.get("valid")) {
            assertThat(UuidParser.parseV7(valid)).as(valid).contains(UUID.fromString(valid));
        }
        for (String invalid : (List<String>) parse.get("invalid")) {
            assertThat(UuidParser.parseV7(invalid)).as(invalid).isEmpty();
        }
        assertThat(UuidParser.parse(null)).isEmpty();
    }

    @Test
    void generateIsMonotonicWithinTheSameMillisecond() {
        Clock clock = Clock.fixed(Instant.ofEpochMilli(1_000), ZoneOffset.UTC);
        UuidV7Generator generator = new UuidV7Generator(clock, new ReplayRandom(new byte[] {0x0F, (byte) 0xFE}));

        UUID first = generator.generate();
        UUID second = generator.generate();
        UUID third = generator.generate();

        assertThat(first.compareTo(second)).isNegative();
        assertThat(second.compareTo(third)).isNegative();
        assertThat(third.getMostSignificantBits() >>> 16).isEqualTo(1_001);
        assertThat(third.version()).isEqualTo(7);
        assertThat(third.variant()).isEqualTo(2);
    }

    @Test
    void defaultGeneratorProducesVersion7() {
        UUID id = new UuidV7Generator(Clock.systemUTC()).generate();

        assertThat(UuidParser.parseV7(id.toString())).contains(id);
    }

    private static final class ReplayRandom extends Random {

        private final byte[] source;
        private int position;

        private ReplayRandom(byte[] source) {
            this.source = source;
        }

        @Override
        public void nextBytes(byte[] bytes) {
            for (int i = 0; i < bytes.length; i++) {
                bytes[i] = position < source.length ? source[position++] : 0;
            }
        }
    }
}
