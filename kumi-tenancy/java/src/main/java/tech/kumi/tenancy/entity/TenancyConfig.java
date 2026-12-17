package tech.kumi.tenancy.entity;

import java.util.Map;
import java.util.function.Function;

public record TenancyConfig(String mode, String tenants, String tenantsFile, String tenantId, String schema) {

    public static final String MODE_KEY = "TENANCY_MODE";
    public static final String TENANTS_KEY = "TENANCY_TENANTS";
    public static final String TENANTS_FILE_KEY = "TENANCY_TENANTS_FILE";
    public static final String TENANT_ID_KEY = "TENANCY_TENANT_ID";
    public static final String SCHEMA_KEY = "TENANCY_SCHEMA";

    public static TenancyConfig readConfig(Function<String, String> lookup) {
        return new TenancyConfig(
                readValue(lookup, MODE_KEY),
                readValue(lookup, TENANTS_KEY),
                readValue(lookup, TENANTS_FILE_KEY),
                readValue(lookup, TENANT_ID_KEY),
                readValue(lookup, SCHEMA_KEY));
    }

    public static TenancyConfig readConfig(Map<String, String> values) {
        return readConfig(values::get);
    }

    public TenancyModeEnum parseMode() {
        return TenancyModeEnum.parseMode(mode);
    }

    private static String readValue(Function<String, String> lookup, String key) {
        String value = lookup.apply(key);
        return value == null ? "" : value;
    }
}
