package tech.kumi.auth.service;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.NullAndEmptySource;
import org.junit.jupiter.params.provider.ValueSource;

class KeyIdParserTest {

    private static final UUID TENANT = UUID.fromString("01990000-0000-7000-8000-00000000000a");

    @Test
    void buildsAndParsesTheTenantOfAKeyId() {
        String kid = KeyIdParser.buildKeyId(TENANT, 12);

        assertThat(kid).isEqualTo("01990000-0000-7000-8000-00000000000a-v12");
        assertThat(KeyIdParser.parseKeyIdTenant(kid)).contains(TENANT);
    }

    @ParameterizedTest
    @NullAndEmptySource
    @ValueSource(
            strings = {
                "-v1",
                "authtest",
                "01990000-0000-7000-8000-00000000000a",
                "01990000-0000-7000-8000-00000000000a-v",
                "01990000-0000-7000-8000-00000000000a-v0",
                "01990000-0000-7000-8000-00000000000a-v01",
                "01990000-0000-7000-8000-00000000000a-vx",
                "01990000-0000-7000-8000-00000000000A-v1",
                "00000000-0000-0000-0000-000000000000-v1",
                "acme-v1"
            })
    void rejectsAKeyIdWithoutTenantAndVersion(String kid) {
        assertThat(KeyIdParser.parseKeyIdTenant(kid)).isEmpty();
    }
}
