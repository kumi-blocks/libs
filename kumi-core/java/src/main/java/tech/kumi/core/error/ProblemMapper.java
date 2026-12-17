package tech.kumi.core.error;

import tech.kumi.contracts.kumi.errors.ErrorCode;

public abstract class ProblemMapper {

    private ProblemMapper() {}

    public static ProblemResponseDTO toProblem(Throwable error, String instance, String traceId) {
        KumiException kumi = findKumiException(error);
        if (kumi == null) {
            kumi = new KumiException(ErrorCode.INTERNAL_ERROR, "");
        }
        ErrorDefinition definition = kumi.getDefinition();
        return ProblemResponseDTO.builder()
                .type(ProblemResponseDTO.TYPE_BASE_URI + definition.code())
                .title(definition.title())
                .status(definition.status())
                .code(definition.code())
                .detail(kumi.getDetail())
                .instance(instance)
                .traceId(traceId)
                .errors(kumi.getFields())
                .build();
    }

    public static KumiException findKumiException(Throwable error) {
        for (Throwable current = error; current != null; current = current.getCause()) {
            if (current instanceof KumiException kumi) {
                return kumi;
            }
        }
        return null;
    }
}
