package tech.kumi.auth.entity;

import java.util.List;
import java.util.UUID;

public record ExternalIssuer(
        String tenantClaim, List<String> scopeClaims, String scopePrefix, UUID singleTenant, boolean sharedTenancy) {

    public static final String DEFAULT_TENANT_CLAIM = "tid";
    public static final String DEFAULT_SCOPE_CLAIM = "scope";

    public ExternalIssuer {
        tenantClaim = tenantClaim == null || tenantClaim.isBlank() ? DEFAULT_TENANT_CLAIM : tenantClaim.strip();
        scopeClaims = scopeClaims == null
                ? List.of()
                : scopeClaims.stream()
                        .map(String::strip)
                        .filter(name -> !name.isEmpty())
                        .toList();
        if (scopeClaims.isEmpty()) {
            scopeClaims = List.of(DEFAULT_SCOPE_CLAIM);
        }
        scopePrefix = scopePrefix == null ? "" : scopePrefix;
    }
}
