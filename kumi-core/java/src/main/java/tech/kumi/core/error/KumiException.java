package tech.kumi.core.error;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import tech.kumi.contracts.kumi.errors.ErrorCode;

public class KumiException extends RuntimeException {

    private final transient ErrorDefinition definition;
    private final String detail;
    private final List<FieldError> fields;
    private final Map<String, String> headers;

    public KumiException(ErrorDefinition definition, String detail) {
        this(definition, detail, null, List.of(), Map.of());
    }

    public KumiException(ErrorDefinition definition, String detail, Throwable cause) {
        this(definition, detail, cause, List.of(), Map.of());
    }

    public KumiException(ErrorCode code, String detail) {
        this(ErrorDefinitionMapper.toDefinition(code), detail);
    }

    public KumiException(ErrorCode code, String detail, Throwable cause) {
        this(ErrorDefinitionMapper.toDefinition(code), detail, cause);
    }

    private KumiException(
            ErrorDefinition definition,
            String detail,
            Throwable cause,
            List<FieldError> fields,
            Map<String, String> headers) {
        super(buildMessage(definition, detail), cause);
        this.definition = definition;
        this.detail = detail == null ? "" : detail;
        this.fields = List.copyOf(fields);
        this.headers = Map.copyOf(headers);
    }

    public KumiException withFields(FieldError... added) {
        List<FieldError> merged = new ArrayList<>(fields);
        merged.addAll(List.of(added));
        return new KumiException(definition, detail, getCause(), merged, headers);
    }

    public KumiException withHeader(String name, String value) {
        Map<String, String> merged = new LinkedHashMap<>(headers);
        merged.put(name, value);
        return new KumiException(definition, detail, getCause(), fields, merged);
    }

    public ErrorDefinition getDefinition() {
        return definition;
    }

    public String getCode() {
        return definition.code();
    }

    public String getDetail() {
        return detail;
    }

    public List<FieldError> getFields() {
        return fields;
    }

    public Map<String, String> getHeaders() {
        return headers;
    }

    public boolean hasCode(ErrorCode code) {
        return definition.code().equals(code.code());
    }

    private static String buildMessage(ErrorDefinition definition, String detail) {
        String message = definition.code() + " " + definition.name();
        return detail == null || detail.isEmpty() ? message : message + ": " + detail;
    }
}
