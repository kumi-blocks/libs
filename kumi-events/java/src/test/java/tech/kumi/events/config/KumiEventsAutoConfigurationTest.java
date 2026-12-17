package tech.kumi.events.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.mockito.Mockito.mock;

import java.util.List;
import javax.sql.DataSource;
import org.junit.jupiter.api.Test;
import org.springframework.boot.autoconfigure.AutoConfigurations;
import org.springframework.boot.test.context.runner.ApplicationContextRunner;
import tech.kumi.core.config.KumiCoreAutoConfiguration;
import tech.kumi.events.entity.EventConsumerConfig;
import tech.kumi.events.service.EventConsumerFactory;
import tech.kumi.events.service.IEventDeduper;
import tech.kumi.events.service.IRelayTenantSource;
import tech.kumi.events.service.KafkaEventConsumer;
import tech.kumi.events.service.OutboxRelayService;
import tech.kumi.events.service.OutboxRelayWorker;
import tech.kumi.store.config.KumiStoreAutoConfiguration;
import tech.kumi.tenancy.config.KumiTenancyAutoConfiguration;

class KumiEventsAutoConfigurationTest {

    private final ApplicationContextRunner runner = new ApplicationContextRunner()
            .withConfiguration(AutoConfigurations.of(
                    KumiCoreAutoConfiguration.class,
                    KumiTenancyAutoConfiguration.class,
                    KumiStoreAutoConfiguration.class,
                    KumiEventsAutoConfiguration.class))
            .withBean(DataSource.class, () -> mock(DataSource.class))
            .withPropertyValues("TENANCY_TENANTS=01900000-0000-7000-8000-000000000001=acme");

    @Test
    void workerModeRegistersTheRelayAndStartsConsumers() {
        runner.withPropertyValues(
                        "kumi.events.brokers=localhost:1",
                        "kumi.events.source=kumi/test",
                        "kumi.events.relay.batch-size=10")
                .run(context -> {
                    assertThat(context)
                            .hasSingleBean(IEventDeduper.class)
                            .hasSingleBean(OutboxRelayService.class)
                            .hasSingleBean(OutboxRelayWorker.class)
                            .hasSingleBean(EventConsumerFactory.class);
                    assertThat(context.getBean(IRelayTenantSource.class).listTenants())
                            .hasSize(1);
                    assertThat(context.getBean(KumiEventsProperties.class)
                                    .getRelay()
                                    .getBatchSize())
                            .isEqualTo(10);
                    KafkaEventConsumer consumer = context.getBean(EventConsumerFactory.class)
                            .createConsumer(
                                    EventConsumerConfig.builder()
                                            .name("c")
                                            .topics(List.of("t"))
                                            .build(),
                                    event -> {});
                    assertThat(consumer.isAutoStartup()).isTrue();
                    assertThat(consumer.getName()).isEqualTo("c");
                    assertThat(consumer.isRunning()).isFalse();
                });
    }

    @Test
    void apiModeKeepsTheLifecyclesOff() {
        runner.withPropertyValues(
                        "kumi.events.brokers=localhost:1", "kumi.events.source=kumi/test", "kumi.worker.enabled=false")
                .run(context -> {
                    assertThat(context)
                            .hasSingleBean(OutboxRelayService.class)
                            .doesNotHaveBean(OutboxRelayWorker.class);
                    assertThat(context.getBean(EventConsumerFactory.class)
                                    .createConsumer(
                                            EventConsumerConfig.builder()
                                                    .name("c")
                                                    .topics(List.of("t"))
                                                    .build(),
                                            event -> {})
                                    .isAutoStartup())
                            .isFalse();
                });
    }

    @Test
    void withoutBrokersOnlyTheDeduperIsRegistered() {
        runner.run(context -> assertThat(context)
                .hasSingleBean(IEventDeduper.class)
                .doesNotHaveBean(EventConsumerFactory.class)
                .doesNotHaveBean(OutboxRelayService.class));
    }
}
