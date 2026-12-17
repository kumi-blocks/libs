package tech.kumi.auth.api.interceptor;

import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import lombok.RequiredArgsConstructor;
import lombok.extern.slf4j.Slf4j;
import org.springframework.http.HttpHeaders;
import org.springframework.web.method.HandlerMethod;
import org.springframework.web.servlet.HandlerInterceptor;
import org.springframework.web.servlet.HandlerMapping;
import tech.kumi.auth.context.AuthContext;
import tech.kumi.auth.entity.AuthClaims;
import tech.kumi.auth.service.RoutePolicy;
import tech.kumi.auth.service.TokenVerifier;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;

@Slf4j
@RequiredArgsConstructor
public class AuthInterceptor implements HandlerInterceptor {

    private final TokenVerifier verifier;
    private final RoutePolicy policy;

    @Override
    public boolean preHandle(HttpServletRequest request, HttpServletResponse response, Object handler) {
        if (!(handler instanceof HandlerMethod)) {
            return true;
        }
        String pattern = buildPattern(request);
        try {
            AuthClaims claims = verifier.verifyAuthorization(request.getHeader(HttpHeaders.AUTHORIZATION));
            request.setAttribute(AuthContext.CLAIMS_ATTRIBUTE, claims);
            policy.authorize(claims, pattern);
            return true;
        } catch (KumiException e) {
            throw decorateError(e, pattern);
        }
    }

    public static String buildPattern(HttpServletRequest request) {
        Object pattern = request.getAttribute(HandlerMapping.BEST_MATCHING_PATTERN_ATTRIBUTE);
        return request.getMethod() + " " + (pattern == null ? request.getRequestURI() : pattern);
    }

    private static KumiException decorateError(KumiException error, String pattern) {
        if (error.hasCode(ErrorCode.UNAVAILABLE)) {
            log.error("[c=AuthInterceptor][m=preHandle] Token verification unavailable - route={}", pattern, error);
            return error;
        }
        if (error.hasCode(ErrorCode.INSUFFICIENT_SCOPE)) {
            log.info(
                    "[c=AuthInterceptor][m=preHandle] Request denied - route={}, detail={}",
                    pattern,
                    error.getDetail());
            return error.withHeader(HttpHeaders.WWW_AUTHENTICATE, "Bearer error=\"insufficient_scope\"");
        }
        log.info("[c=AuthInterceptor][m=preHandle] Token rejected - route={}, detail={}", pattern, error.getDetail());
        return error.withHeader(HttpHeaders.WWW_AUTHENTICATE, "Bearer error=\"invalid_token\"");
    }
}
