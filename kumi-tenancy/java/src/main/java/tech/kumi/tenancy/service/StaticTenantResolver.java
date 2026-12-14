package tech.kumi.tenancy.service;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import org.yaml.snakeyaml.LoaderOptions;
import org.yaml.snakeyaml.Yaml;
import org.yaml.snakeyaml.constructor.SafeConstructor;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;
import tech.kumi.core.id.UuidParser;
import tech.kumi.tenancy.entity.TenancyConfig;
import tech.kumi.tenancy.entity.TenancyModeEnum;
import tech.kumi.tenancy.entity.Tenant;
import tech.kumi.tenancy.exception.TenancyConfigException;

public class StaticTenantResolver implements ITenantResolver {

    private static final UUID NIL = new UUID(0, 0);
    private static final Set<String> ENTRY_FIELDS = Set.of("id", "schema");

    private final Map<UUID, Tenant> tenants;

    public StaticTenantResolver(TenancyConfig config) {
        List<String[]> entries = loadEntries(config);
        if (entries.isEmpty()) {
            throw new TenancyConfigException("no tenants configured");
        }
        Map<UUID, Tenant> built = new LinkedHashMap<>();
        Set<String> schemas = new HashSet<>();
        for (String[] entry : entries) {
            Tenant tenant = buildTenant(entry[0], entry[1]);
            if (built.containsKey(tenant.id())) {
                throw new TenancyConfigException("tenant " + tenant.id() + " configured twice");
            }
            if (!schemas.add(tenant.schema())) {
                throw new TenancyConfigException("schema \"" + tenant.schema() + "\" assigned to more than one tenant");
            }
            built.put(tenant.id(), tenant);
        }
        this.tenants = Map.copyOf(built);
    }

    @Override
    public Tenant resolve(UUID tenantId) {
        Tenant tenant = tenants.get(tenantId);
        if (tenant == null) {
            throw new KumiException(ErrorCode.TENANT_NOT_RESOLVED, "unknown tenant");
        }
        return tenant;
    }

    public List<Tenant> listTenants() {
        return tenants.values().stream()
                .sorted(Comparator.comparing(tenant -> tenant.id().toString()))
                .toList();
    }

    private static List<String[]> loadEntries(TenancyConfig config) {
        if (config.parseMode() == TenancyModeEnum.SINGLE) {
            if (!config.tenants().isEmpty() || !config.tenantsFile().isEmpty()) {
                throw new TenancyConfigException(
                        "TENANCY_TENANTS and TENANCY_TENANTS_FILE are only valid in shared mode");
            }
            List<String[]> single = new ArrayList<>();
            single.add(new String[] {config.tenantId(), config.schema()});
            return single;
        }
        if (!config.tenantId().isEmpty() || !config.schema().isEmpty()) {
            throw new TenancyConfigException("TENANCY_TENANT_ID and TENANCY_SCHEMA are only valid in single mode");
        }
        if (!config.tenants().isEmpty() && !config.tenantsFile().isEmpty()) {
            throw new TenancyConfigException("set TENANCY_TENANTS or TENANCY_TENANTS_FILE, not both");
        }
        return config.tenantsFile().isEmpty()
                ? parseTenantsList(config.tenants())
                : readTenantsFile(config.tenantsFile());
    }

    private static List<String[]> parseTenantsList(String list) {
        List<String[]> entries = new ArrayList<>();
        for (String raw : list.split(",")) {
            String item = raw.strip();
            if (item.isEmpty()) {
                continue;
            }
            int separator = item.indexOf('=');
            if (separator < 0) {
                throw new TenancyConfigException(
                        "invalid TENANCY_TENANTS entry \"" + item + "\", expected <tenant_id>=<schema>");
            }
            entries.add(new String[] {item.substring(0, separator), item.substring(separator + 1)});
        }
        return entries;
    }

    @SuppressWarnings("unchecked")
    private static List<String[]> readTenantsFile(String path) {
        Object root;
        try {
            root = new Yaml(new SafeConstructor(new LoaderOptions())).load(Files.readString(Path.of(path)));
        } catch (IOException e) {
            throw new TenancyConfigException("read tenants file", e);
        } catch (RuntimeException e) {
            throw new TenancyConfigException("parse tenants file " + path, e);
        }
        List<String[]> entries = new ArrayList<>();
        if (root == null) {
            return entries;
        }
        if (!(root instanceof Map<?, ?> map) || !(map.get("tenants") instanceof List<?> list)) {
            throw new TenancyConfigException("parse tenants file " + path + ": expected a tenants list");
        }
        for (Object item : list) {
            Map<String, Object> entry = (Map<String, Object>) item;
            if (!ENTRY_FIELDS.containsAll(entry.keySet())) {
                throw new TenancyConfigException("parse tenants file " + path + ": unknown field in " + entry.keySet());
            }
            entries.add(new String[] {String.valueOf(entry.get("id")), String.valueOf(entry.get("schema"))});
        }
        return entries;
    }

    private static Tenant buildTenant(String id, String schema) {
        UUID tenantId = UuidParser.parse(id)
                .filter(uuid -> !NIL.equals(uuid))
                .orElseThrow(() -> new TenancyConfigException("invalid tenant id \"" + id + "\""));
        SchemaValidator.validateSchema(schema);
        return new Tenant(tenantId, schema);
    }
}
