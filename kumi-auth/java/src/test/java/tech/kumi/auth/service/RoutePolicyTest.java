package tech.kumi.auth.service;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatCode;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.catchThrowableOfType;

import java.time.Instant;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;
import tech.kumi.auth.entity.AuthClaims;
import tech.kumi.core.error.KumiException;

class RoutePolicyTest {

    private final RoutePolicy policy = new RoutePolicy(
            Map.of("POST /v1/ledgers", "ledger:ledgers:write", "GET /v1/ledgers", "ledger:ledgers:read"),
            Set.of("GET /v1/me"));

    @Test
    void authorizeIsDenyByDefault() {
        AuthClaims claims = buildClaims("ledger:ledgers:read");

        assertThatCode(() -> policy.authorize(claims, "GET /v1/ledgers")).doesNotThrowAnyException();
        assertThatCode(() -> policy.authorize(claims, "GET /v1/me")).doesNotThrowAnyException();
        assertThat(codeOf(claims, "POST /v1/ledgers")).isEqualTo("KUMI-0004");
        assertThat(codeOf(claims, "DELETE /v1/ledgers")).isEqualTo("KUMI-0004");
        assertThat(codeOf(null, "GET /v1/me")).isEqualTo("KUMI-0002");
        assertThat(codeOf(null, "GET /v1/ledgers")).isEqualTo("KUMI-0002");
        assertThat(codeOf(claims, "GET /anything")).isEqualTo("KUMI-0004");
        assertThat(RoutePolicy.createDenyAll().listPatterns()).isEmpty();
    }

    @Test
    void listsPatternsAndPermissions() {
        assertThat(policy.listPatterns()).containsExactly("GET /v1/ledgers", "GET /v1/me", "POST /v1/ledgers");
        assertThat(policy.listPermissions()).containsExactly("ledger:ledgers:read", "ledger:ledgers:write");
    }

    @Test
    void rejectsInvalidPolicies() {
        assertThatThrownBy(() -> new RoutePolicy(Map.of("GET /x", "ledger"), Set.of()))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("GET /x");
        assertThatThrownBy(() -> new RoutePolicy(Map.of("GET /x", "a:b"), Set.of("GET /x")))
                .isInstanceOf(IllegalArgumentException.class);
    }

    private String codeOf(AuthClaims claims, String pattern) {
        KumiException error = catchThrowableOfType(KumiException.class, () -> policy.authorize(claims, pattern));
        return error == null ? null : error.getCode();
    }

    private static AuthClaims buildClaims(String... scopes) {
        return new AuthClaims(null, "s", "c", List.of(scopes), "i", Instant.EPOCH, Instant.EPOCH);
    }
}
