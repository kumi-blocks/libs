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
import tech.kumi.auth.entity.Revocation;
import tech.kumi.auth.integration.jwks.StaticJwksClientAdapter;
import tech.kumi.auth.support.ConformanceFile;
import tech.kumi.core.error.KumiException;

class TokenConformanceTest {

    private static final ConformanceFile FILE = ConformanceFile.read("tokens.yaml");

    private static final Clock CLOCK = Clock.fixed(readInstant(FILE.readValue("now")), ZoneOffset.UTC);

    @Test
    void everyTokenCaseHasTheExpectedResult() {
        List<Map<String, Object>> cases = FILE.readCases("tokens");
        assertThat(cases).hasSize(25);
        assertCases(createVerifier(null), cases);
    }

    @Test
    @SuppressWarnings("unchecked")
    void everyRevocationCaseHasTheExpectedResult() {
        Map<String, Object> section = FILE.readSection("revocation");
        RevocationRegistry registry =
                new RevocationRegistry(DurationStyle.detectAndParse((String) section.get("lookback")), CLOCK);
        for (Map<String, Object> entry : (List<Map<String, Object>>) section.get("entries")) {
            registry.record(new Revocation(
                    UUID.fromString((String) entry.get("tenant_id")),
                    (String) entry.get("subject"),
                    (String) entry.get("client_id"),
                    readInstant(entry.get("not_before"))));
        }
        List<Map<String, Object>> cases = (List<Map<String, Object>>) section.get("tokens");
        assertThat(cases).hasSize(8);
        assertCases(createVerifier(registry), cases);
    }

    private static TokenVerifier createVerifier(RevocationRegistry revocations) {
        return new TokenVerifier(
                new StaticJwksClientAdapter((String) FILE.readValue("jwks")),
                (String) FILE.readValue("issuer"),
                (String) FILE.readValue("audience"),
                DurationStyle.detectAndParse((String) FILE.readValue("leeway")),
                CLOCK,
                revocations);
    }

    private static Instant readInstant(Object value) {
        return value instanceof Date date ? date.toInstant() : Instant.parse(String.valueOf(value));
    }

    @SuppressWarnings("unchecked")
    private static void assertCases(TokenVerifier verifier, List<Map<String, Object>> cases) {
        for (Map<String, Object> c : cases) {
            String name = (String) c.get("name");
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
                assertThat(claims.scopes()).as(name).isEqualTo(expect.get("scopes"));
                assertThat(claims.issuer()).as(name).isEqualTo(FILE.readValue("issuer"));
            }
        }
    }

    @Test
    @SuppressWarnings("unchecked")
    void everyPermissionCaseHasTheExpectedResult() {
        for (Map<String, Object> c : FILE.readCases("permissions")) {
            AuthClaims claims =
                    new AuthClaims(null, "", "", (List<String>) c.get("scopes"), "", Instant.EPOCH, Instant.EPOCH);
            assertThat(claims.allows((String) c.get("require")))
                    .as((String) c.get("name"))
                    .isEqualTo(c.get("allowed"));
        }
        for (Map<String, Object> c : FILE.readCases("permission_formats")) {
            String permission = (String) c.get("permission");
            assertThat(PermissionParser.isValidPermission(permission))
                    .as(permission)
                    .isEqualTo(c.get("valid"));
        }
    }
}
