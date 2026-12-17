package tech.kumi.tenancy.service;

import java.util.Optional;
import java.util.UUID;
import lombok.RequiredArgsConstructor;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;
import tech.kumi.core.id.UuidParser;
import tech.kumi.tenancy.entity.Tenant;

@RequiredArgsConstructor
public class TenantClaimService {

    private static final UUID NIL = new UUID(0, 0);

    private final ITenantResolver resolver;

    public Tenant resolveClaim(Optional<String> claim) {
        String value =
                claim.orElseThrow(() -> new KumiException(ErrorCode.TENANT_NOT_RESOLVED, "token has no tid claim"));
        UUID tenantId = parseTenantId(value)
                .orElseThrow(() -> new KumiException(ErrorCode.TENANT_NOT_RESOLVED, "invalid tenant id"));
        return resolver.resolve(tenantId);
    }

    public static Optional<UUID> parseTenantId(String value) {
        return UuidParser.parse(value).filter(uuid -> !NIL.equals(uuid));
    }
}
