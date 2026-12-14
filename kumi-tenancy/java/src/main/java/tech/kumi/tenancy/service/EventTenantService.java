package tech.kumi.tenancy.service;

import java.util.Map;
import java.util.UUID;
import lombok.RequiredArgsConstructor;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.Tenant;

@RequiredArgsConstructor
public class EventTenantService {

    public static final String EVENT_TENANT_EXTENSION = "tenantid";

    private final ITenantResolver resolver;

    public void injectTenant(Map<String, Object> extensions) {
        Tenant tenant = TenantContext.requireTenant();
        extensions.put(EVENT_TENANT_EXTENSION, tenant.id().toString());
    }

    public UUID extractTenantId(Map<String, ?> extensions) {
        Object value = extensions.get(EVENT_TENANT_EXTENSION);
        if (!(value instanceof String raw)) {
            throw new KumiException(ErrorCode.TENANT_NOT_RESOLVED, "event has no valid tenantid");
        }
        return TenantClaimService.parseTenantId(raw)
                .orElseThrow(() -> new KumiException(ErrorCode.TENANT_NOT_RESOLVED, "event has no valid tenantid"));
    }

    public Tenant restoreTenant(Map<String, ?> extensions) {
        return resolver.resolve(extractTenantId(extensions));
    }
}
