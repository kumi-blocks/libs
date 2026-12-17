package tech.kumi.core.dto;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.springframework.boot.autoconfigure.AutoConfigurations;
import org.springframework.boot.jackson.autoconfigure.JacksonAutoConfiguration;
import org.springframework.boot.test.context.runner.ApplicationContextRunner;
import tech.kumi.core.error.FieldError;
import tech.kumi.core.error.ProblemResponseDTO;
import tech.kumi.core.page.PageInfoDTO;
import tools.jackson.databind.json.JsonMapper;

class DtoJsonSnapshotTest {

    private static final Path ROOT = Path.of("src", "test", "resources", "snapshots");

    private static JsonMapper mapper;

    @BeforeAll
    static void buildMapper() {
        AtomicReference<JsonMapper> built = new AtomicReference<>();
        new ApplicationContextRunner()
                .withConfiguration(AutoConfigurations.of(JacksonAutoConfiguration.class))
                .run(context -> built.set(context.getBean(JsonMapper.class)));
        mapper = built.get();
    }

    @Test
    void pageInfoKeepsItsWireForm() throws IOException {
        assertSnapshot(
                "page-info-more",
                PageInfoDTO.builder().nextCursor("eyJpZCI6MX0").hasMore(true).build());
        assertSnapshot("page-info-last", PageInfoDTO.builder().hasMore(false).build());
    }

    @Test
    void problemKeepsItsWireForm() throws IOException {
        assertSnapshot(
                "problem-full",
                ProblemResponseDTO.builder()
                        .type(ProblemResponseDTO.TYPE_BASE_URI + "KUMI-0001")
                        .title("Invalid request")
                        .status(400)
                        .code("KUMI-0001")
                        .detail("the request has invalid fields")
                        .instance("/v1/clients")
                        .traceId("4bf92f3577b34da6a3ce929d0e0e4736")
                        .errors(List.of(
                                new FieldError("name", "KUMI-0010", "must not be blank"),
                                new FieldError("type", "KUMI-0010")))
                        .build());
        assertSnapshot(
                "problem-minimal",
                ProblemResponseDTO.builder()
                        .type(ProblemResponseDTO.TYPE_BASE_URI + "KUMI-0002")
                        .title("Unauthenticated")
                        .status(401)
                        .code("KUMI-0002")
                        .detail("")
                        .traceId("")
                        .errors(List.of())
                        .build());
    }

    private static void assertSnapshot(String name, Object value) throws IOException {
        String json = mapper.writeValueAsString(value);
        Path file = ROOT.resolve(name + ".json");
        if (Boolean.getBoolean("kumi.snapshots.update")) {
            Files.createDirectories(ROOT);
            Files.writeString(file, json, StandardCharsets.UTF_8);
        }
        assertThat(file).as(name).exists();
        assertThat(Files.readString(file, StandardCharsets.UTF_8)).as(name).isEqualTo(json);
    }
}
