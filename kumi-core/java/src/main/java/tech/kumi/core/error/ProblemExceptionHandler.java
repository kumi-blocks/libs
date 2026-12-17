package tech.kumi.core.error;

import jakarta.servlet.http.HttpServletRequest;
import lombok.extern.slf4j.Slf4j;
import org.slf4j.MDC;
import org.springframework.http.HttpHeaders;
import org.springframework.http.HttpStatusCode;
import org.springframework.http.MediaType;
import org.springframework.http.ResponseEntity;
import org.springframework.http.converter.HttpMessageNotReadableException;
import org.springframework.web.ErrorResponse;
import org.springframework.web.bind.MethodArgumentNotValidException;
import org.springframework.web.bind.annotation.ExceptionHandler;
import org.springframework.web.bind.annotation.RestControllerAdvice;
import org.springframework.web.method.annotation.MethodArgumentTypeMismatchException;
import tech.kumi.contracts.kumi.errors.ErrorCode;

@Slf4j
@RestControllerAdvice
public class ProblemExceptionHandler {

    private static final String TRACE_ID_KEY = "traceId";

    @ExceptionHandler(KumiException.class)
    public ResponseEntity<ProblemResponseDTO> handleKumiException(KumiException error, HttpServletRequest request) {
        if (error.getDefinition().status() >= 500) {
            log.error(
                    "[c=ProblemExceptionHandler][m=handleKumiException] Request failed - code={}, path={}",
                    error.getCode(),
                    request.getRequestURI(),
                    error);
        }
        return buildResponse(error, request);
    }

    @ExceptionHandler(MethodArgumentNotValidException.class)
    public ResponseEntity<ProblemResponseDTO> handleInvalidArgument(
            MethodArgumentNotValidException error, HttpServletRequest request) {
        FieldError[] fields = error.getBindingResult().getFieldErrors().stream()
                .map(field ->
                        new FieldError(field.getField(), ErrorCode.INVALID_FIELD.code(), field.getDefaultMessage()))
                .toArray(FieldError[]::new);
        return buildResponse(
                new KumiException(ErrorCode.VALIDATION_FAILED, "Request body is invalid.").withFields(fields), request);
    }

    @ExceptionHandler({HttpMessageNotReadableException.class, MethodArgumentTypeMismatchException.class})
    public ResponseEntity<ProblemResponseDTO> handleUnreadableRequest(Exception error, HttpServletRequest request) {
        return buildResponse(new KumiException(ErrorCode.VALIDATION_FAILED, "Request is invalid."), request);
    }

    @ExceptionHandler(Throwable.class)
    public ResponseEntity<ProblemResponseDTO> handleUnexpected(Throwable error, HttpServletRequest request) {
        KumiException kumi = ProblemMapper.findKumiException(error);
        if (kumi != null) {
            return handleKumiException(kumi, request);
        }
        if (error instanceof ErrorResponse framework
                && framework.getStatusCode().value() < 500) {
            return buildResponse(new KumiException(toErrorCode(framework.getStatusCode()), ""), request);
        }
        log.error(
                "[c=ProblemExceptionHandler][m=handleUnexpected] Unexpected error - path={}",
                request.getRequestURI(),
                error);
        return buildResponse(error, request);
    }

    private ResponseEntity<ProblemResponseDTO> buildResponse(Throwable error, HttpServletRequest request) {
        ProblemResponseDTO problem = ProblemMapper.toProblem(error, request.getRequestURI(), MDC.get(TRACE_ID_KEY));
        HttpHeaders headers = new HttpHeaders();
        KumiException kumi = ProblemMapper.findKumiException(error);
        if (kumi != null) {
            kumi.getHeaders().forEach(headers::set);
        }
        return ResponseEntity.status(problem.status())
                .headers(headers)
                .contentType(MediaType.parseMediaType(ProblemResponseDTO.CONTENT_TYPE))
                .body(problem);
    }

    private static ErrorCode toErrorCode(HttpStatusCode status) {
        if (status.value() == 404 || status.value() == 405) {
            return ErrorCode.NOT_FOUND;
        }
        if (status.value() == 503) {
            return ErrorCode.UNAVAILABLE;
        }
        return status.is4xxClientError() ? ErrorCode.VALIDATION_FAILED : ErrorCode.INTERNAL_ERROR;
    }
}
