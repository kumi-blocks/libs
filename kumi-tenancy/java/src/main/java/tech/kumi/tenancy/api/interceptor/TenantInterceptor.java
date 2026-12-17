package tech.kumi.tenancy.api.interceptor;

import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import lombok.RequiredArgsConstructor;
import org.springframework.web.method.HandlerMethod;
import org.springframework.web.servlet.HandlerInterceptor;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.service.TenantClaimService;

@RequiredArgsConstructor
public class TenantInterceptor implements HandlerInterceptor {

    private final TenantClaimService claimService;
    private final ITenantClaimSource claimSource;

    @Override
    public boolean preHandle(HttpServletRequest request, HttpServletResponse response, Object handler) {
        if (handler instanceof HandlerMethod) {
            TenantContext.setTenant(claimService.resolveClaim(claimSource.readTenantClaim(request)));
        }
        return true;
    }

    @Override
    public void afterCompletion(
            HttpServletRequest request, HttpServletResponse response, Object handler, Exception ex) {
        TenantContext.clearTenant();
    }
}
