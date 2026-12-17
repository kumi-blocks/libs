package tech.kumi.store.mapper;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.util.List;
import org.junit.jupiter.api.Test;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;

class SearchPathMapperTest {

    @Test
    void searchPathIsTheQuotedTenantSchemaWithoutSuffixes() {
        assertThat(SearchPathMapper.toSearchPath("acme", List.of())).isEqualTo("\"acme\"");
        assertThat(SearchPathMapper.toSearchPath("acme", null)).isEqualTo("\"acme\"");
    }

    @Test
    void suffixesReplaceTheSchemaInTheGivenOrder() {
        assertThat(SearchPathMapper.toSearchPath("acme", List.of("ledger", "catalog")))
                .isEqualTo("\"acme_ledger\", \"acme_catalog\"");
    }

    @Test
    void unusableSchemaIsAnInternalError() {
        for (String schema : List.of("public", "Acme", "pg_x")) {
            assertThatThrownBy(() -> SearchPathMapper.toSearchPath(schema, List.of()))
                    .isInstanceOfSatisfying(
                            KumiException.class,
                            error -> assertThat(error.hasCode(ErrorCode.INTERNAL_ERROR))
                                    .isTrue());
        }
        assertThatThrownBy(() -> SearchPathMapper.toSearchPath("acme", List.of("Bad-Suffix")))
                .isInstanceOf(KumiException.class);
    }
}
