package tech.kumi.tenancy.context;

import java.util.Optional;
import java.util.function.Supplier;
import org.slf4j.MDC;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;
import tech.kumi.tenancy.entity.Tenant;

public abstract class TenantContext {

    public static final String MDC_KEY = "tenant_id";

    private static final ThreadLocal<Tenant> CURRENT = new ThreadLocal<>();

    private TenantContext() {}

    public static Optional<Tenant> findTenant() {
        return Optional.ofNullable(CURRENT.get());
    }

    public static Tenant requireTenant() {
        return findTenant().orElseThrow(() -> new KumiException(ErrorCode.TENANT_NOT_RESOLVED, "no tenant in context"));
    }

    public static void setTenant(Tenant tenant) {
        CURRENT.set(tenant);
        MDC.put(MDC_KEY, tenant.id().toString());
    }

    public static void clearTenant() {
        CURRENT.remove();
        MDC.remove(MDC_KEY);
    }

    public static <T> T callWithTenant(Tenant tenant, Supplier<T> action) {
        Tenant previous = CURRENT.get();
        setTenant(tenant);
        try {
            return action.get();
        } finally {
            if (previous == null) {
                clearTenant();
            } else {
                setTenant(previous);
            }
        }
    }

    public static void runWithTenant(Tenant tenant, Runnable action) {
        callWithTenant(tenant, () -> {
            action.run();
            return null;
        });
    }
}
