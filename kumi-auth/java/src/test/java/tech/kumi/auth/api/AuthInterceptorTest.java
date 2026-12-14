package tech.kumi.auth.api;

import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.content;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.header;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RestController;
import tech.kumi.auth.api.interceptor.AuthInterceptor;
import tech.kumi.auth.api.interceptor.ClaimsTenantSource;
import tech.kumi.auth.context.AuthContext;
import tech.kumi.auth.integration.jwks.StaticJwksClientAdapter;
import tech.kumi.auth.service.RoutePolicy;
import tech.kumi.auth.service.TokenVerifier;
import tech.kumi.auth.support.TestIssuer;
import tech.kumi.core.error.ProblemExceptionHandler;
import tech.kumi.tenancy.api.interceptor.TenantInterceptor;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.TenancyConfig;
import tech.kumi.tenancy.service.StaticTenantResolver;
import tech.kumi.tenancy.service.TenantClaimService;

class AuthInterceptorTest {

    private final TestIssuer issuer = new TestIssuer(TestIssuer.TENANT_KEY_ID);
    private final Instant now = Instant.now();
    private MockMvc mvc;

    @BeforeEach
    void setUp() {
        TokenVerifier verifier = new TokenVerifier(
                new StaticJwksClientAdapter(issuer.buildJwks()),
                TestIssuer.ISSUER,
                TestIssuer.AUDIENCE,
                Duration.ofSeconds(30),
                Clock.systemUTC());
        RoutePolicy policy = new RoutePolicy(
                Map.of(
                        "POST /v1/ledgers", "ledger:ledgers:write",
                        "GET /v1/ledgers/{ledger_id}", "ledger:ledgers:read"),
                Set.of("GET /v1/me"));
        StaticTenantResolver resolver = new StaticTenantResolver(
                TenancyConfig.readConfig(Map.of(TenancyConfig.TENANTS_KEY, TestIssuer.TENANT + "=acme")));
        mvc = MockMvcBuilders.standaloneSetup(new LedgerController())
                .setControllerAdvice(new ProblemExceptionHandler())
                .addInterceptors(
                        new AuthInterceptor(verifier, policy),
                        new TenantInterceptor(new TenantClaimService(resolver), new ClaimsTenantSource()))
                .build();
    }

    @Test
    void missingTokenIsUnauthenticated() throws Exception {
        mvc.perform(post("/v1/ledgers"))
                .andExpect(status().isUnauthorized())
                .andExpect(content().contentType("application/problem+json"))
                .andExpect(header().string("WWW-Authenticate", "Bearer error=\"invalid_token\""))
                .andExpect(jsonPath("$.code").value("KUMI-0002"));
    }

    @Test
    void missingScopeIsInsufficientScope() throws Exception {
        mvc.perform(post("/v1/ledgers")
                        .header("Authorization", "Bearer " + issuer.signToken(now, "ledger:ledgers:read")))
                .andExpect(status().isForbidden())
                .andExpect(header().string("WWW-Authenticate", "Bearer error=\"insufficient_scope\""))
                .andExpect(jsonPath("$.code").value("KUMI-0004"));
    }

    @Test
    void grantedScopeReachesTheHandlerWithTenantAndClaims() throws Exception {
        mvc.perform(get("/v1/ledgers/abc")
                        .header("Authorization", "Bearer " + issuer.signToken(now, "ledger:ledgers:read")))
                .andExpect(status().isOk())
                .andExpect(content().string("abc acme user-1"));
    }

    @Test
    void authenticatedOnlyRouteNeedsNoScope() throws Exception {
        mvc.perform(get("/v1/me").header("Authorization", "Bearer " + issuer.signToken(now)))
                .andExpect(status().isOk())
                .andExpect(content().string(TestIssuer.TENANT));
    }

    @Test
    void routeWithoutPolicyIsDenied() throws Exception {
        mvc.perform(get("/v1/unlisted")
                        .header("Authorization", "Bearer " + issuer.signToken(now, "ledger:ledgers:read")))
                .andExpect(status().isForbidden())
                .andExpect(jsonPath("$.code").value("KUMI-0004"));
    }

    @Test
    void tokenSignedByAnotherKeyIsRejected() throws Exception {
        TestIssuer other = new TestIssuer(TestIssuer.TENANT_KEY_ID);
        mvc.perform(get("/v1/me").header("Authorization", "Bearer " + other.signToken(now)))
                .andExpect(status().isUnauthorized())
                .andExpect(jsonPath("$.code").value("KUMI-0002"));
    }

    @RestController
    static class LedgerController {

        @PostMapping("/v1/ledgers")
        String createLedger() {
            return "created";
        }

        @GetMapping("/v1/ledgers/{ledger_id}")
        String readLedger(@PathVariable("ledger_id") String ledgerId) {
            return ledgerId + " " + TenantContext.requireTenant().schema() + " "
                    + AuthContext.requireClaims().subject();
        }

        @GetMapping("/v1/me")
        String readMe() {
            return AuthContext.requireClaims().tenantId().toString();
        }

        @GetMapping("/v1/unlisted")
        String readUnlisted() {
            return "unlisted";
        }
    }
}
