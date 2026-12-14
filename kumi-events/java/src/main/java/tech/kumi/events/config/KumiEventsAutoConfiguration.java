package tech.kumi.events.config;

import java.time.Clock;
import java.util.HashMap;
import java.util.Map;
import javax.sql.DataSource;
import org.apache.kafka.clients.producer.KafkaProducer;
import org.apache.kafka.clients.producer.Producer;
import org.apache.kafka.clients.producer.ProducerConfig;
import org.apache.kafka.common.serialization.ByteArraySerializer;
import org.springframework.boot.autoconfigure.AutoConfiguration;
import org.springframework.boot.autoconfigure.condition.ConditionalOnBean;
import org.springframework.boot.autoconfigure.condition.ConditionalOnMissingBean;
import org.springframework.boot.autoconfigure.condition.ConditionalOnProperty;
import org.springframework.boot.context.properties.EnableConfigurationProperties;
import org.springframework.context.annotation.Bean;
import org.springframework.core.env.Environment;
import tech.kumi.events.repository.InboxRepository;
import tech.kumi.events.repository.OutboxLockRepository;
import tech.kumi.events.service.EventConsumerFactory;
import tech.kumi.events.service.IEventDeduper;
import tech.kumi.events.service.IRelayTenantSource;
import tech.kumi.events.service.OutboxRelayService;
import tech.kumi.events.service.OutboxRelayWorker;
import tech.kumi.events.service.PostgresEventDeduper;
import tech.kumi.store.config.KumiStoreAutoConfiguration;
import tech.kumi.store.repository.OutboxRepository;
import tech.kumi.store.service.TenantTransactionService;
import tech.kumi.tenancy.service.EventTenantService;
import tech.kumi.tenancy.service.StaticTenantResolver;

@AutoConfiguration(after = KumiStoreAutoConfiguration.class)
@ConditionalOnBean(TenantTransactionService.class)
@EnableConfigurationProperties(KumiEventsProperties.class)
public class KumiEventsAutoConfiguration {

    public static final String WORKER_ENABLED_PROPERTY = "kumi.worker.enabled";

    @Bean
    @ConditionalOnMissingBean
    public OutboxLockRepository outboxLockRepository(DataSource dataSource) {
        return new OutboxLockRepository(dataSource);
    }

    @Bean
    @ConditionalOnMissingBean
    public InboxRepository inboxRepository(DataSource dataSource) {
        return new InboxRepository(dataSource);
    }

    @Bean
    @ConditionalOnMissingBean(IEventDeduper.class)
    public PostgresEventDeduper postgresEventDeduper(
            TenantTransactionService tenantTransactionService, InboxRepository inboxRepository) {
        return new PostgresEventDeduper(tenantTransactionService, inboxRepository);
    }

    @Bean
    @ConditionalOnMissingBean(IRelayTenantSource.class)
    @ConditionalOnBean(StaticTenantResolver.class)
    public IRelayTenantSource relayTenantSource(StaticTenantResolver staticTenantResolver) {
        return staticTenantResolver::listTenants;
    }

    @Bean(destroyMethod = "close")
    @ConditionalOnMissingBean(name = "kumiEventProducer")
    @ConditionalOnProperty(name = "kumi.events.brokers")
    public Producer<byte[], byte[]> kumiEventProducer(KumiEventsProperties properties) {
        Map<String, Object> config = new HashMap<>();
        config.put(ProducerConfig.BOOTSTRAP_SERVERS_CONFIG, String.join(",", properties.getBrokers()));
        config.put(ProducerConfig.ACKS_CONFIG, "all");
        config.put(ProducerConfig.ENABLE_IDEMPOTENCE_CONFIG, true);
        config.put(ProducerConfig.DELIVERY_TIMEOUT_MS_CONFIG, (int)
                properties.getRelay().getPublishTimeout().toMillis());
        config.put(ProducerConfig.REQUEST_TIMEOUT_MS_CONFIG, (int)
                properties.getRelay().getPublishTimeout().toMillis());
        config.put(ProducerConfig.LINGER_MS_CONFIG, 0);
        return new KafkaProducer<>(config, new ByteArraySerializer(), new ByteArraySerializer());
    }

    @Bean
    @ConditionalOnMissingBean
    @ConditionalOnBean(name = "kumiEventProducer")
    public EventConsumerFactory eventConsumerFactory(
            KumiEventsProperties properties,
            Producer<byte[], byte[]> kumiEventProducer,
            IEventDeduper eventDeduper,
            EventTenantService eventTenantService,
            Clock clock,
            Environment environment) {
        return new EventConsumerFactory(
                properties.getBrokers(),
                kumiEventProducer,
                eventDeduper,
                eventTenantService,
                clock,
                environment.getProperty(WORKER_ENABLED_PROPERTY, Boolean.class, true));
    }

    @Bean
    @ConditionalOnMissingBean
    @ConditionalOnBean(name = "kumiEventProducer")
    @ConditionalOnProperty(name = "kumi.events.source")
    public OutboxRelayService outboxRelayService(
            TenantTransactionService tenantTransactionService,
            OutboxRepository outboxRepository,
            OutboxLockRepository outboxLockRepository,
            Producer<byte[], byte[]> kumiEventProducer,
            KumiEventsProperties properties) {
        return new OutboxRelayService(
                tenantTransactionService,
                outboxRepository,
                outboxLockRepository,
                kumiEventProducer,
                properties.getSource(),
                properties.getRelay().getBatchSize(),
                properties.getRelay().getPublishTimeout());
    }

    @Bean
    @ConditionalOnMissingBean
    @ConditionalOnBean({OutboxRelayService.class, IRelayTenantSource.class})
    @ConditionalOnProperty(name = WORKER_ENABLED_PROPERTY, havingValue = "true", matchIfMissing = true)
    public OutboxRelayWorker outboxRelayWorker(
            OutboxRelayService outboxRelayService,
            IRelayTenantSource relayTenantSource,
            KumiEventsProperties properties) {
        return new OutboxRelayWorker(
                outboxRelayService,
                relayTenantSource,
                properties.getRelay().getPollInterval(),
                properties.getRelay().getDrainTimeout(),
                true);
    }
}
