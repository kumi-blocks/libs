package tech.kumi.tenancy.support;

import java.io.IOException;
import java.io.InputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.yaml.snakeyaml.LoaderOptions;
import org.yaml.snakeyaml.Yaml;
import org.yaml.snakeyaml.constructor.SafeConstructor;

public final class ConformanceFile {

    private final Map<String, Object> root;

    private ConformanceFile(Map<String, Object> root) {
        this.root = root;
    }

    public static ConformanceFile read(String name) {
        try (InputStream in = Files.newInputStream(Path.of("..", "conformance", name))) {
            Yaml yaml = new Yaml(new SafeConstructor(new LoaderOptions()));
            return new ConformanceFile(yaml.load(in));
        } catch (IOException e) {
            throw new IllegalStateException("read conformance file " + name, e);
        }
    }

    public Object readValue(String key) {
        return root.get(key);
    }

    @SuppressWarnings("unchecked")
    public List<Map<String, Object>> readCases(String section) {
        return (List<Map<String, Object>>) root.get(section);
    }

    @SuppressWarnings("unchecked")
    public Map<String, Object> readSection(String section) {
        return (Map<String, Object>) root.get(section);
    }
}
