package tech.kumi.core.error;

import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.content;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.header;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import jakarta.validation.Valid;
import jakarta.validation.constraints.NotBlank;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.slf4j.MDC;
import org.springframework.http.MediaType;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RestController;
import tech.kumi.contracts.kumi.errors.ErrorCode;

class ProblemExceptionHandlerTest {

    private MockMvc mvc;

    @BeforeEach
    void setUp() {
        mvc = MockMvcBuilders.standaloneSetup(new FailingController())
                .setControllerAdvice(new ProblemExceptionHandler())
                .build();
    }

    @Test
    void kumiExceptionBecomesProblemJsonWithHeaders() throws Exception {
        MDC.put("traceId", "4bf92f3577b34da6a3ce929d0e0e4736");
        try {
            mvc.perform(get("/kumi"))
                    .andExpect(status().isUnauthorized())
                    .andExpect(content().contentType("application/problem+json"))
                    .andExpect(header().string("WWW-Authenticate", "Bearer error=\"invalid_token\""))
                    .andExpect(jsonPath("$.type").value("https://kumi.dev/errors/KUMI-0002"))
                    .andExpect(jsonPath("$.code").value("KUMI-0002"))
                    .andExpect(jsonPath("$.instance").value("/kumi"))
                    .andExpect(jsonPath("$.trace_id").value("4bf92f3577b34da6a3ce929d0e0e4736"));
        } finally {
            MDC.clear();
        }
    }

    @Test
    void serverSideKumiExceptionIsStillAProblem() throws Exception {
        mvc.perform(get("/unavailable"))
                .andExpect(status().isServiceUnavailable())
                .andExpect(jsonPath("$.code").value("KUMI-0015"));
    }

    @Test
    void unexpectedErrorNeverLeaksItsMessage() throws Exception {
        mvc.perform(get("/boom"))
                .andExpect(status().isInternalServerError())
                .andExpect(jsonPath("$.code").value("KUMI-0014"))
                .andExpect(jsonPath("$.detail").doesNotExist())
                .andExpect(
                        content().string(org.hamcrest.Matchers.not(org.hamcrest.Matchers.containsString("10.0.0.12"))));
    }

    @Test
    void wrappedKumiExceptionKeepsItsCode() throws Exception {
        mvc.perform(get("/wrapped"))
                .andExpect(status().isConflict())
                .andExpect(jsonPath("$.code").value("KUMI-0006"));
    }

    @Test
    void invalidBodyIsValidationFailedWithFields() throws Exception {
        mvc.perform(post("/validated").contentType(MediaType.APPLICATION_JSON).content("{\"name\":\"\"}"))
                .andExpect(status().isBadRequest())
                .andExpect(jsonPath("$.code").value("KUMI-0001"))
                .andExpect(jsonPath("$.errors[0].field").value("name"))
                .andExpect(jsonPath("$.errors[0].code").value("KUMI-0010"));
    }

    @Test
    void unreadableBodyIsValidationFailed() throws Exception {
        mvc.perform(post("/validated").contentType(MediaType.APPLICATION_JSON).content("{"))
                .andExpect(status().isBadRequest())
                .andExpect(jsonPath("$.code").value("KUMI-0001"));
    }

    @Test
    void typeMismatchIsValidationFailed() throws Exception {
        mvc.perform(get("/numbers/abc"))
                .andExpect(status().isBadRequest())
                .andExpect(jsonPath("$.code").value("KUMI-0001"));
    }

    @Test
    void unsupportedMethodIsNotFound() throws Exception {
        mvc.perform(post("/kumi"))
                .andExpect(status().isNotFound())
                .andExpect(jsonPath("$.code").value("KUMI-0005"));
    }

    @RestController
    static class FailingController {

        @GetMapping("/kumi")
        String failWithKumi() {
            throw new KumiException(ErrorCode.UNAUTHENTICATED, "invalid token")
                    .withHeader("WWW-Authenticate", "Bearer error=\"invalid_token\"");
        }

        @GetMapping("/unavailable")
        String failUnavailable() {
            throw new KumiException(ErrorCode.UNAVAILABLE, "keys unavailable");
        }

        @GetMapping("/boom")
        String failUnexpectedly() {
            throw new IllegalStateException("pq: connection refused to 10.0.0.12");
        }

        @GetMapping("/wrapped")
        String failWrapped() {
            throw new IllegalStateException(new KumiException(ErrorCode.CONFLICT, "busy"));
        }

        @GetMapping("/numbers/{value}")
        String readNumber(@PathVariable int value) {
            return Integer.toString(value);
        }

        @PostMapping("/validated")
        String createValidated(@Valid @RequestBody NamedRequestDTO body) {
            return body.name();
        }
    }

    record NamedRequestDTO(@NotBlank String name) {}
}
