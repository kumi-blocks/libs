package tech.kumi.runtime.entity;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.time.Duration;
import java.util.Map;
import org.junit.jupiter.api.Test;

class RuntimeConfigTest {

    @Test
    void defaultsMatchTheGoRuntime() {
        RuntimeConfig config = RuntimeConfig.readConfig(Map.<String, String>of()::get);

        assertThat(config)
                .isEqualTo(new RuntimeConfig(
                        RunModeEnum.ALL,
                        ":8080",
                        ":8081",
                        "local",
                        Duration.ofSeconds(25),
                        Duration.ofSeconds(3),
                        false));
    }

    @Test
    void runModeSelectsApiAndWorker() {
        assertThat(RunModeEnum.parseMode("api").runsApi()).isTrue();
        assertThat(RunModeEnum.parseMode("api").runsWorker()).isFalse();
        assertThat(RunModeEnum.parseMode("worker").runsApi()).isFalse();
        assertThat(RunModeEnum.parseMode("worker").runsWorker()).isTrue();
        assertThat(RunModeEnum.parseMode("all").runsApi()).isTrue();
        assertThatThrownBy(() -> RunModeEnum.parseMode("cron")).hasMessageContaining("RUN_MODE");
    }

    @Test
    void parseAddressAcceptsGoStyleAddresses() {
        assertThat(RuntimeConfig.parseAddress(":8081").getPort()).isEqualTo(8081);
        assertThat(RuntimeConfig.parseAddress(":8081").getAddress().isAnyLocalAddress())
                .isTrue();
        assertThat(RuntimeConfig.parseAddress("127.0.0.1:9000").getHostString()).isEqualTo("127.0.0.1");
        assertThatThrownBy(() -> RuntimeConfig.parseAddress("8081")).isInstanceOf(IllegalStateException.class);
    }
}
