package tech.kumi.runtime.config;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;
import org.springframework.boot.autoconfigure.AutoConfigurations;
import org.springframework.boot.test.context.runner.ApplicationContextRunner;
import tech.kumi.runtime.entity.RunModeEnum;
import tech.kumi.runtime.service.AdminServer;
import tech.kumi.runtime.service.ShutdownDrainLifecycle;

class KumiRuntimeAutoConfigurationTest {

    @Test
    void startsTheAdminServerOnTheAdminAddress() {
        new ApplicationContextRunner()
                .withConfiguration(AutoConfigurations.of(KumiRuntimeAutoConfiguration.class))
                .withPropertyValues("RUN_MODE=worker", "ADMIN_ADDR=127.0.0.1:0", "SHUTDOWN_DRAIN_DELAY=0s")
                .run(context -> {
                    assertThat(context.getBean(RunModeEnum.class)).isEqualTo(RunModeEnum.WORKER);
                    assertThat(context).hasSingleBean(ShutdownDrainLifecycle.class);
                    assertThat(context.getBean(AdminServer.class).readPort()).isPositive();
                });
    }
}
