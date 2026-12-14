package tech.kumi.core.config;

import static org.assertj.core.api.Assertions.assertThat;

import java.time.Clock;
import org.junit.jupiter.api.Test;
import org.springframework.boot.autoconfigure.AutoConfigurations;
import org.springframework.boot.test.context.runner.ApplicationContextRunner;
import org.springframework.boot.test.context.runner.WebApplicationContextRunner;
import tech.kumi.core.error.ProblemExceptionHandler;
import tech.kumi.core.id.UuidV7Generator;

class KumiCoreAutoConfigurationTest {

    @Test
    void webApplicationGetsTheProblemHandler() {
        new WebApplicationContextRunner()
                .withConfiguration(AutoConfigurations.of(KumiCoreAutoConfiguration.class))
                .run(context -> {
                    assertThat(context).hasSingleBean(Clock.class);
                    assertThat(context).hasSingleBean(UuidV7Generator.class);
                    assertThat(context).hasSingleBean(ProblemExceptionHandler.class);
                });
    }

    @Test
    void nonWebApplicationSkipsTheProblemHandler() {
        new ApplicationContextRunner()
                .withConfiguration(AutoConfigurations.of(KumiCoreAutoConfiguration.class))
                .run(context -> {
                    assertThat(context).hasSingleBean(UuidV7Generator.class);
                    assertThat(context).doesNotHaveBean(ProblemExceptionHandler.class);
                });
    }
}
