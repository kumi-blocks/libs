package tech.kumi.auth.context;

import java.util.Optional;
import org.springframework.web.context.request.RequestAttributes;
import org.springframework.web.context.request.RequestContextHolder;
import tech.kumi.auth.entity.AuthClaims;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;

public abstract class AuthContext {

    public static final String CLAIMS_ATTRIBUTE = AuthContext.class.getName() + ".claims";

    private AuthContext() {}

    public static Optional<AuthClaims> findClaims() {
        RequestAttributes attributes = RequestContextHolder.getRequestAttributes();
        if (attributes == null) {
            return Optional.empty();
        }
        return Optional.ofNullable(
                (AuthClaims) attributes.getAttribute(CLAIMS_ATTRIBUTE, RequestAttributes.SCOPE_REQUEST));
    }

    public static AuthClaims requireClaims() {
        return findClaims().orElseThrow(() -> new KumiException(ErrorCode.UNAUTHENTICATED, "no verified token"));
    }
}
