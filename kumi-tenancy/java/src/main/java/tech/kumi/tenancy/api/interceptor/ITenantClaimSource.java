package tech.kumi.tenancy.api.interceptor;

import jakarta.servlet.http.HttpServletRequest;
import java.util.Optional;

public interface ITenantClaimSource {

    Optional<String> readTenantClaim(HttpServletRequest request);
}
