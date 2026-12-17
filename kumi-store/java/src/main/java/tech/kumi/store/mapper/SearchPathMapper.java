package tech.kumi.store.mapper;

import java.util.List;
import java.util.stream.Collectors;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;
import tech.kumi.tenancy.exception.TenancyConfigException;
import tech.kumi.tenancy.service.SchemaValidator;

public abstract class SearchPathMapper {

    private SearchPathMapper() {}

    public static String toSearchPath(String schema, List<String> suffixes) {
        String quoted = quoteSchema(schema);
        if (suffixes == null || suffixes.isEmpty()) {
            return quoted;
        }
        return suffixes.stream()
                .map(suffix -> quoteSchema(schema + "_" + suffix))
                .collect(Collectors.joining(", "));
    }

    private static String quoteSchema(String schema) {
        try {
            SchemaValidator.validateSchema(schema);
        } catch (TenancyConfigException e) {
            throw new KumiException(ErrorCode.INTERNAL_ERROR, "tenant has an unusable schema", e);
        }
        return "\"" + schema + "\"";
    }
}
