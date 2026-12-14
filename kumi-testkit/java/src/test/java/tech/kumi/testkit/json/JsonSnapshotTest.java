package tech.kumi.testkit.json;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Instant;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class JsonSnapshotTest {

    record Sample(String name, Instant at) {}

    @TempDir
    Path root;

    @Test
    void comparesTheWireBytesAndReadsThemBack() throws Exception {
        Files.writeString(root.resolve("sample.json"), "{\"name\":\"a\",\"at\":\"2026-12-14T12:00:00Z\"}");
        JsonSnapshot snapshot = new JsonSnapshot(JsonSnapshot.buildBootMapper(), root);

        snapshot.assertRoundTrip("sample", new Sample("a", Instant.parse("2026-12-14T12:00:00Z")), Sample.class);

        assertThatThrownBy(() -> snapshot.assertSerialized("sample", new Sample("b", null)))
                .isInstanceOf(AssertionError.class);
        assertThatThrownBy(() -> snapshot.assertSerialized("missing", new Sample("a", null)))
                .isInstanceOf(AssertionError.class);
    }

    @Test
    void writesTheSnapshotWhenAskedTo() throws Exception {
        System.setProperty(JsonSnapshot.UPDATE_PROPERTY, "true");
        try {
            new JsonSnapshot(JsonSnapshot.buildBootMapper(), root).assertSerialized("written", new Sample("w", null));
        } finally {
            System.clearProperty(JsonSnapshot.UPDATE_PROPERTY);
        }

        assertThat(root.resolve("written.json")).hasContent("{\"name\":\"w\",\"at\":null}");
    }
}
