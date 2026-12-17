package tech.kumi.tenancy.context;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.catchThrowableOfType;

import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.slf4j.MDC;
import tech.kumi.core.error.KumiException;
import tech.kumi.tenancy.entity.Tenant;

class TenantContextTest {

    private static final Tenant ACME = new Tenant(UUID.fromString("01900000-0000-7000-8000-000000000001"), "acme");
    private static final Tenant GLOBEX = new Tenant(UUID.fromString("01900000-0000-7000-8000-000000000002"), "globex");

    @Test
    void requireTenantFailsWithoutTenant() {
        KumiException error = catchThrowableOfType(KumiException.class, TenantContext::requireTenant);

        assertThat(error.getCode()).isEqualTo("KUMI-0013");
    }

    @Test
    void callWithTenantRestoresThePreviousTenant() {
        TenantContext.runWithTenant(ACME, () -> {
            String inner = TenantContext.callWithTenant(
                    GLOBEX, () -> TenantContext.requireTenant().schema());
            assertThat(inner).isEqualTo("globex");
            assertThat(TenantContext.requireTenant()).isEqualTo(ACME);
            assertThat(MDC.get(TenantContext.MDC_KEY)).isEqualTo(ACME.id().toString());
        });

        assertThat(TenantContext.findTenant()).isEmpty();
        assertThat(MDC.get(TenantContext.MDC_KEY)).isNull();
    }
}
