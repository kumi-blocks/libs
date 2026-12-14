package tech.kumi.core.error;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;
import tech.kumi.contracts.kumi.errors.ErrorCode;

class KumiExceptionTest {

    @Test
    void messageCarriesCodeNameAndDetail() {
        KumiException error = new KumiException(ErrorCode.NOT_FOUND, "ledger not found");

        assertThat(error.getMessage()).isEqualTo("KUMI-0005 not_found: ledger not found");
        assertThat(new KumiException(ErrorCode.CONFLICT, null).getMessage()).isEqualTo("KUMI-0006 conflict");
    }

    @Test
    void withFieldsAndHeadersKeepTheOriginalUntouched() {
        IllegalStateException cause = new IllegalStateException("boom");
        KumiException base = new KumiException(ErrorCode.UNAUTHENTICATED, "invalid token", cause);

        KumiException enriched =
                base.withFields(new FieldError("a", "KUMI-0010")).withHeader("WWW-Authenticate", "Bearer");

        assertThat(base.getFields()).isEmpty();
        assertThat(base.getHeaders()).isEmpty();
        assertThat(enriched.getFields()).containsExactly(new FieldError("a", "KUMI-0010"));
        assertThat(enriched.getHeaders()).containsEntry("WWW-Authenticate", "Bearer");
        assertThat(enriched.getCause()).isSameAs(cause);
        assertThat(enriched.hasCode(ErrorCode.UNAUTHENTICATED)).isTrue();
        assertThat(enriched.hasCode(ErrorCode.CONFLICT)).isFalse();
    }

    @Test
    void problemMapperFindsAWrappedKumiException() {
        KumiException inner = new KumiException(ErrorCode.CONFLICT, "busy");

        ProblemResponseDTO problem = ProblemMapper.toProblem(new RuntimeException(inner), "/x", null);

        assertThat(problem.code()).isEqualTo("KUMI-0006");
        assertThat(problem.status()).isEqualTo(409);
        assertThat(problem.detail()).isEqualTo("busy");
    }
}
