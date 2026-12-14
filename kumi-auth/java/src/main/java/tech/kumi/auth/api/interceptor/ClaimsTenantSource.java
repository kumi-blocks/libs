package tech.kumi.auth.api.interceptor;

import jakarta.servlet.http.HttpServletRequest;
import java.util.Optional;
import tech.kumi.auth.context.AuthContext;
import tech.kumi.auth.entity.AuthClaims;
import tech.kumi.tenancy.api.interceptor.ITenantClaimSource;

public class ClaimsTenantSource implements ITenantClaimSource {

    @Override
    public Optional<String> readTenantClaim(HttpServletRequest request) {
        return Optional.ofNullable((AuthClaims) request.getAttribute(AuthContext.CLAIMS_ATTRIBUTE))
                .map(claims -> claims.tenantId().toString());
    }
}
