package tech.kumi.auth.service;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.catchThrowableOfType;

import java.time.Clock;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.Date;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.springframework.boot.convert.DurationStyle;
import tech.kumi.auth.entity.AuthClaims;
import tech.kumi.auth.entity.ExternalIssuer;
import tech.kumi.auth.integration.jwks.StaticJwksClientAdapter;
import tech.kumi.auth.support.ConformanceFile;
import tech.kumi.core.error.KumiException;

class ExternalTokenConformanceTest {

    private static final ConformanceFile FILE = ConformanceFile.read("external-tokens.yaml");

    @Test
    @SuppressWarnings("unchecked")
    void everyExternalConfigGivesTheExpectedResult() {
        Object now = FILE.readValue("now");
        Instant instant = now instanceof Date date ? date.toInstant() : Instant.parse(String.valueOf(now));
        Clock clock = Clock.fixed(instant, ZoneOffset.UTC);
        String issuer = (String) FILE.readValue("issuer");
        List<Map<String, Object>> configs = FILE.readCases("configs");
        assertThat(configs).hasSize(4);
        int checked = 0;
        for (Map<String, Object> config : configs) {
            String single = (String) config.get("single_tenant");
            ExternalIssuer external = new ExternalIssuer(
                    (String) config.get("tenant_claim"),
                    (List<String>) config.get("scope_claims"),
                    (String) config.get("scope_prefix"),
                    single == null ? null : UUID.fromString(single),
                    Boolean.TRUE.equals(config.get("shared_tenancy")));
            TokenVerifier verifier = new TokenVerifier(
                    new StaticJwksClientAdapter((String) FILE.readValue("jwks")),
                    issuer,
                    (String) config.get("audience"),
                    DurationStyle.detectAndParse((String) FILE.readValue("leeway")),
                    clock,
                    external);
            for (Map<String, Object> c : (List<Map<String, Object>>) config.get("tokens")) {
                String name = config.get("name") + " / " + c.get("name");
                String token = (String) c.get("token");
                Map<String, Object> expect = (Map<String, Object>) c.get("expect");
                if (expect.containsKey("code")) {
                    KumiException error = catchThrowableOfType(KumiException.class, () -> verifier.verify(token));
                    assertThat(error).as(name).isNotNull();
                    assertThat(error.getCode()).as(name).isEqualTo(expect.get("code"));
                } else {
                    AuthClaims claims = verifier.verify(token);
                    assertThat(claims.tenantId()).as(name).hasToString((String) expect.get("tid"));
                    assertThat(claims.subject()).as(name).isEqualTo(expect.get("sub"));
                    assertThat(claims.clientId()).as(name).isEqualTo(expect.get("client_id"));
                    assertThat(claims.scopes()).as(name).isEqualTo(expect.getOrDefault("scopes", List.of()));
                }
                checked++;
            }
        }
        assertThat(checked).isEqualTo(19);
    }
}
