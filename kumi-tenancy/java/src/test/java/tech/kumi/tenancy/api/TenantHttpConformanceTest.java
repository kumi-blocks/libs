package tech.kumi.tenancy.api;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.content;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import java.util.Map;
import java.util.Optional;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Test;
import org.springframework.http.MediaType;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.request.MockHttpServletRequestBuilder;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RestController;
import tech.kumi.core.error.ProblemExceptionHandler;
import tech.kumi.tenancy.api.interceptor.TenantInterceptor;
import tech.kumi.tenancy.context.TenantContext;
import tech.kumi.tenancy.entity.TenancyConfig;
import tech.kumi.tenancy.service.StaticTenantResolver;
import tech.kumi.tenancy.service.TenantClaimService;
import tech.kumi.tenancy.support.ConformanceFile;

class TenantHttpConformanceTest {

    @Test
    @SuppressWarnings("unchecked")
    void httpCasesResolveOnlyFromTheClaim() throws Exception {
        ConformanceFile file = ConformanceFile.read("http.yaml");
        Map<String, Map<String, String>> modes = (Map<String, Map<String, String>>) file.readValue("modes");
        for (Map<String, Object> c : file.readCases("cases")) {
            String name = (String) c.get("name");
            AtomicReference<String> schema = new AtomicReference<>();
            StaticTenantResolver resolver =
                    new StaticTenantResolver(TenancyConfig.readConfig(modes.get((String) c.get("mode"))));
            Optional<String> claim =
                    c.containsKey("tid") ? Optional.of(String.valueOf(c.get("tid"))) : Optional.empty();
            MockMvc mvc = MockMvcBuilders.standaloneSetup(new EchoController(schema))
                    .setControllerAdvice(new ProblemExceptionHandler())
                    .addInterceptors(new TenantInterceptor(new TenantClaimService(resolver), request -> claim))
                    .build();

            String path = (String) c.getOrDefault("path", "/v1/ping");
            MockHttpServletRequestBuilder request =
                    post(path).contentType(MediaType.APPLICATION_JSON).content((String) c.getOrDefault("body", ""));
            ((Map<String, String>) c.getOrDefault("headers", Map.of())).forEach(request::header);

            int expected = (Integer) c.get("status");
            var result = mvc.perform(request).andExpect(status().is(expected));
            if (expected == 200) {
                assertThat(schema.get()).as(name).isEqualTo(c.get("schema"));
            } else {
                assertThat(schema.get()).as(name).isNull();
                result.andExpect(content().contentType("application/problem+json"))
                        .andExpect(jsonPath("$.code").value("KUMI-0013"))
                        .andExpect(jsonPath("$.instance").value(path.split("\\?")[0]));
            }
            assertThat(TenantContext.findTenant()).as(name).isEmpty();
        }
    }

    @RestController
    static class EchoController {

        private final AtomicReference<String> schema;

        EchoController(AtomicReference<String> schema) {
            this.schema = schema;
        }

        @PostMapping({"/v1/ping", "/v1/tenants/{tenantId}"})
        String readSchema() {
            schema.set(TenantContext.requireTenant().schema());
            return "ok";
        }
    }
}
