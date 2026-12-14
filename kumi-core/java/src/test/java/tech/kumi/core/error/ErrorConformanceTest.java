package tech.kumi.core.error;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.support.ConformanceFile;
import tools.jackson.databind.JsonNode;
import tools.jackson.databind.json.JsonMapper;

class ErrorConformanceTest {

    private static final JsonMapper MAPPER = JsonMapper.builder().build();

    @Test
    void generatedCodesMatchTheBaseCatalog() {
        List<Map<String, Object>> cases =
                ConformanceFile.read("base_codes.yaml").readCases("base_codes");
        assertThat(ErrorCode.values()).hasSameSizeAs(cases);
        for (int i = 0; i < cases.size(); i++) {
            Map<String, Object> expected = cases.get(i);
            ErrorDefinition actual = ErrorDefinitionMapper.toDefinition(ErrorCode.values()[i]);
            assertThat(actual)
                    .isEqualTo(new ErrorDefinition(
                            (String) expected.get("code"),
                            (String) expected.get("name"),
                            (Integer) expected.get("status"),
                            (Integer) expected.get("grpc"),
                            (String) expected.get("title")));
        }
    }

    @Test
    @SuppressWarnings("unchecked")
    void codeFormatFollowsThePattern() {
        Map<String, Object> format = ConformanceFile.read("errors.yaml").readSection("code_format");
        for (String code : (List<String>) format.get("valid")) {
            assertThat(ErrorDefinition.isValidCode(code)).as(code).isTrue();
        }
        for (String code : (List<String>) format.get("invalid")) {
            assertThat(ErrorDefinition.isValidCode(code)).as(code).isFalse();
            assertThatThrownBy(() -> new ErrorDefinition(code, "x", 400, 3, "x"))
                    .isInstanceOf(IllegalArgumentException.class);
        }
    }

    @Test
    @SuppressWarnings("unchecked")
    void problemsMatchTheExpectedBody() {
        for (Map<String, Object> testCase : ConformanceFile.read("errors.yaml").readCases("problems")) {
            Map<String, Object> error = (Map<String, Object>) testCase.get("error");
            Throwable thrown = error.containsKey("unknown")
                    ? new IllegalStateException((String) error.get("unknown"))
                    : buildKumiException(error);
            ProblemResponseDTO problem = ProblemMapper.toProblem(
                    thrown, (String) testCase.get("instance"), (String) testCase.get("trace_id"));
            JsonNode actual = MAPPER.readTree(MAPPER.writeValueAsString(problem));
            assertThat(actual)
                    .as((String) testCase.get("name"))
                    .isEqualTo(MAPPER.valueToTree(testCase.get("expected")));
        }
    }

    @SuppressWarnings("unchecked")
    private static KumiException buildKumiException(Map<String, Object> error) {
        ErrorCode code = findCode((String) error.get("code"));
        List<Map<String, String>> fields = (List<Map<String, String>>) error.getOrDefault("fields", List.of());
        return new KumiException(code, (String) error.get("detail"))
                .withFields(fields.stream()
                        .map(field -> new FieldError(field.get("field"), field.get("code"), field.get("message")))
                        .toArray(FieldError[]::new));
    }

    private static ErrorCode findCode(String code) {
        for (ErrorCode candidate : ErrorCode.values()) {
            if (candidate.code().equals(code)) {
                return candidate;
            }
        }
        throw new IllegalArgumentException(code);
    }
}
