package tech.kumi.tenancy.service;

import java.util.regex.Pattern;
import tech.kumi.tenancy.exception.TenancyConfigException;

public abstract class SchemaValidator {

    private static final Pattern SCHEMA_PATTERN = Pattern.compile("^[a-z][a-z0-9_]{0,62}$");

    private SchemaValidator() {}

    public static void validateSchema(String name) {
        if (name == null || !SCHEMA_PATTERN.matcher(name).matches()) {
            throw new TenancyConfigException("invalid schema name \"" + name + "\", expected " + SCHEMA_PATTERN);
        }
        if ("public".equals(name) || "information_schema".equals(name) || name.startsWith("pg_")) {
            throw new TenancyConfigException("schema name \"" + name + "\" is reserved");
        }
    }
}
