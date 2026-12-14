package tech.kumi.tenancy.service;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatCode;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.catchThrowableOfType;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import tech.kumi.core.error.KumiException;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.TenancyConfig;
import tech.kumi.tenancy.entity.TenancyModeEnum;
import tech.kumi.tenancy.entity.Tenant;
import tech.kumi.tenancy.support.ConformanceFile;

class TenancyConformanceTest {

    @TempDir
    Path dir;

    @Test
    @SuppressWarnings("unchecked")
    void schemaNamesFollowTheCases() {
        ConformanceFile file = ConformanceFile.read("schema.yaml");
        for (String name : (List<String>) file.readValue("valid")) {
            assertThatCode(() -> SchemaValidator.validateSchema(name)).as(name).doesNotThrowAnyException();
        }
        for (String name : (List<String>) file.readValue("invalid")) {
            assertThatThrownBy(() -> SchemaValidator.validateSchema(name))
                    .as(name)
                    .isInstanceOf(IllegalStateException.class);
        }
    }

    @Test
    @SuppressWarnings("unchecked")
    void validConfigsResolveTheirTenants() throws IOException {
        for (Map<String, Object> c : ConformanceFile.read("config.yaml").readCases("valid")) {
            TenancyConfig config = TenancyConfig.readConfig(buildEnv(c));
            StaticTenantResolver resolver = new StaticTenantResolver(config);

            assertThat(config.parseMode()).as((String) c.get("name")).isEqualTo(TenancyModeEnum.parseMode((String)
                    c.get("mode")));
            List<Tenant> expected = ((List<Map<String, String>>) c.get("tenants"))
                    .stream()
                            .map(t -> new Tenant(UUID.fromString(t.get("id")), t.get("schema")))
                            .toList();
            assertThat(resolver.listTenants()).as((String) c.get("name")).isEqualTo(expected);
            expected.forEach(tenant -> assertThat(resolver.resolve(tenant.id())).isEqualTo(tenant));
        }
    }

    @Test
    void invalidConfigsFail() throws IOException {
        for (Map<String, Object> c : ConformanceFile.read("config.yaml").readCases("invalid")) {
            Map<String, String> env = buildEnv(c);
            assertThatThrownBy(() -> new StaticTenantResolver(TenancyConfig.readConfig(env)))
                    .as((String) c.get("name"))
                    .isInstanceOf(IllegalStateException.class);
        }
    }

    @Test
    @SuppressWarnings("unchecked")
    void eventExtensionsFollowTheCases() {
        ConformanceFile file = ConformanceFile.read("events.yaml");
        assertThat(file.readValue("extension")).isEqualTo(EventTenantService.EVENT_TENANT_EXTENSION);
        StaticTenantResolver resolver = new StaticTenantResolver(
                TenancyConfig.readConfig(Map.of(TenancyConfig.TENANTS_KEY, (String) file.readValue("tenants"))));
        EventTenantService service = new EventTenantService(resolver);
        for (Map<String, Object> c : file.readCases("cases")) {
            Map<String, Object> extensions = (Map<String, Object>) c.get("extensions");
            String expected = (String) c.get("tenant_id");
            if (expected == null) {
                KumiException error =
                        catchThrowableOfType(KumiException.class, () -> service.extractTenantId(extensions));
                assertThat(error.getCode()).as((String) c.get("name")).isEqualTo("KUMI-0013");
            } else {
                assertThat(service.extractTenantId(extensions)).hasToString(expected);
            }
            if (Boolean.TRUE.equals(c.get("resolvable"))) {
                assertThat(service.restoreTenant(extensions).id()).hasToString(expected);
            } else {
                KumiException error =
                        catchThrowableOfType(KumiException.class, () -> service.restoreTenant(extensions));
                assertThat(error.getCode()).as((String) c.get("name")).isEqualTo("KUMI-0013");
            }
        }
    }

    @Test
    void injectTenantWritesTheExtensionFromTheContext() {
        Tenant tenant = new Tenant(UUID.fromString("01900000-0000-7000-8000-000000000001"), "acme");
        EventTenantService service = new EventTenantService(id -> tenant);
        Map<String, Object> extensions = new HashMap<>(Map.of("tenantid", "other", "kept", "yes"));

        TenantContext.runWithTenant(tenant, () -> service.injectTenant(extensions));

        assertThat(extensions).containsEntry("tenantid", tenant.id().toString()).containsEntry("kept", "yes");
        KumiException error = catchThrowableOfType(KumiException.class, () -> service.injectTenant(new HashMap<>()));
        assertThat(error.getCode()).isEqualTo("KUMI-0013");
    }

    @SuppressWarnings("unchecked")
    private Map<String, String> buildEnv(Map<String, Object> c) throws IOException {
        Map<String, String> env = new HashMap<>();
        ((Map<String, Object>) c.getOrDefault("env", Map.of())).forEach((k, v) -> env.put(k, String.valueOf(v)));
        if (c.containsKey("file")) {
            Path file = Files.createTempFile(dir, "tenants", ".yaml");
            Files.writeString(file, (String) c.get("file"));
            env.put(TenancyConfig.TENANTS_FILE_KEY, file.toString());
        }
        return env;
    }
}
