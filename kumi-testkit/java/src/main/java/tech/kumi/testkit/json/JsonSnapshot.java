package tech.kumi.testkit.json;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.concurrent.atomic.AtomicReference;
import org.springframework.boot.autoconfigure.AutoConfigurations;
import org.springframework.boot.jackson.autoconfigure.JacksonAutoConfiguration;
import org.springframework.boot.test.context.runner.ApplicationContextRunner;
import tools.jackson.databind.json.JsonMapper;

public class JsonSnapshot {

    public static final String UPDATE_PROPERTY = "kumi.snapshots.update";
    public static final Path DEFAULT_ROOT = Path.of("src", "test", "resources", "snapshots");

    private final JsonMapper mapper;
    private final Path root;

    public JsonSnapshot() {
        this(buildBootMapper(), DEFAULT_ROOT);
    }

    public JsonSnapshot(JsonMapper mapper, Path root) {
        this.mapper = mapper;
        this.root = root;
    }

    public static JsonMapper buildBootMapper() {
        AtomicReference<JsonMapper> mapper = new AtomicReference<>();
        new ApplicationContextRunner()
                .withConfiguration(AutoConfigurations.of(JacksonAutoConfiguration.class))
                .run(context -> mapper.set(context.getBean(JsonMapper.class)));
        return mapper.get();
    }

    public void assertSerialized(String name, Object value) {
        String json = mapper.writeValueAsString(value);
        Path file = root.resolve(name + ".json");
        if (Boolean.getBoolean(UPDATE_PROPERTY)) {
            writeSnapshot(file, json);
        }
        assertThat(file).as("snapshot %s", name).exists();
        assertThat(readSnapshot(file)).as("snapshot %s", name).isEqualTo(json);
    }

    public <T> void assertRoundTrip(String name, T value, Class<T> type) {
        assertSerialized(name, value);
        assertThat(mapper.readValue(readSnapshot(root.resolve(name + ".json")), type))
                .as("snapshot %s read back", name)
                .isEqualTo(value);
    }

    private static void writeSnapshot(Path file, String json) {
        try {
            Files.createDirectories(file.getParent());
            Files.writeString(file, json, StandardCharsets.UTF_8);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    private static String readSnapshot(Path file) {
        try {
            return Files.readString(file, StandardCharsets.UTF_8);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }
}
