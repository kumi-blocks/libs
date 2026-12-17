package tech.kumi.core.error;

import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonProperty;
import com.fasterxml.jackson.annotation.JsonPropertyOrder;
import java.util.List;
import lombok.Builder;

@Builder
@JsonPropertyOrder({"type", "title", "status", "code", "detail", "instance", "trace_id", "errors"})
public record ProblemResponseDTO(
        @JsonProperty("type") String type,
        @JsonProperty("title") String title,
        @JsonProperty("status") int status,
        @JsonProperty("code") String code,

        @JsonProperty("detail") @JsonInclude(JsonInclude.Include.NON_EMPTY)
        String detail,

        @JsonProperty("instance") @JsonInclude(JsonInclude.Include.NON_EMPTY)
        String instance,

        @JsonProperty("trace_id") @JsonInclude(JsonInclude.Include.NON_EMPTY)
        String traceId,

        @JsonProperty("errors") @JsonInclude(JsonInclude.Include.NON_EMPTY)
        List<FieldError> errors) {

    public static final String CONTENT_TYPE = "application/problem+json";
    public static final String TYPE_BASE_URI = "https://kumi.dev/errors/";
}
