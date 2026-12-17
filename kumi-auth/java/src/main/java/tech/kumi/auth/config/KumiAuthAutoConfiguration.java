package tech.kumi.auth.config;

import java.net.http.HttpClient;
import java.time.Clock;
import java.time.Duration;
import org.springframework.boot.autoconfigure.AutoConfiguration;
import org.springframework.boot.autoconfigure.condition.ConditionalOnClass;
import org.springframework.boot.autoconfigure.condition.ConditionalOnExpression;
import org.springframework.boot.autoconfigure.condition.ConditionalOnMissingBean;
import org.springframework.boot.autoconfigure.condition.ConditionalOnProperty;
import org.springframework.boot.autoconfigure.condition.ConditionalOnWebApplication;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.core.Ordered;
import org.springframework.core.env.Environment;
import org.springframework.web.servlet.config.annotation.InterceptorRegistry;
import org.springframework.web.servlet.config.annotation.WebMvcConfigurer;
import tech.kumi.auth.api.interceptor.AuthInterceptor;
import tech.kumi.auth.api.interceptor.ClaimsTenantSource;
import tech.kumi.auth.entity.AuthConfig;
import tech.kumi.auth.integration.jwks.IJwksClientPort;
import tech.kumi.auth.integration.jwks.JwksClientAdapter;
import tech.kumi.auth.integration.kafka.AccessRevocationWatcher;
import tech.kumi.auth.integration.kafka.KeyRotationWatcher;
import tech.kumi.auth.service.RevocationRegistry;
import tech.kumi.auth.service.RoutePolicy;
import tech.kumi.auth.service.TokenVerifier;
import tech.kumi.tenancy.api.interceptor.ITenantClaimSource;
import tech.kumi.tenancy.config.KumiTenancyAutoConfiguration;

@AutoConfiguration(after = KumiTenancyAutoConfiguration.class)
public class KumiAuthAutoConfiguration {

    public static final int AUTH_INTERCEPTOR_ORDER = Ordered.HIGHEST_PRECEDENCE;

    @Bean
    @ConditionalOnMissingBean
    public AuthConfig authConfig(Environment environment) {
        AuthConfig config = AuthConfig.readConfig(environment::getProperty);
        config.validate();
        return config;
    }

    @Bean
    @ConditionalOnMissingBean
    public IJwksClientPort jwksClientPort(AuthConfig config, Clock clock) {
        HttpClient client =
                HttpClient.newBuilder().connectTimeout(Duration.ofSeconds(5)).build();
        return new JwksClientAdapter(
                config.jwksUrl(), client, clock, config.jwksRefreshEvery(), config.jwksMinRefreshWait());
    }

    @Bean
    @ConditionalOnMissingBean
    public RevocationRegistry revocationRegistry(AuthConfig config, Clock clock) {
        return new RevocationRegistry(config.revocationLookback(), clock);
    }

    @Bean
    @ConditionalOnMissingBean
    public TokenVerifier tokenVerifier(
            IJwksClientPort keys, AuthConfig config, Clock clock, RevocationRegistry revocations) {
        return new TokenVerifier(keys, config.issuer(), config.audience(), config.leeway(), clock, revocations);
    }

    @Bean
    @ConditionalOnMissingBean
    public RoutePolicy routePolicy() {
        return RoutePolicy.createDenyAll();
    }

    @Bean
    @ConditionalOnMissingBean
    public ITenantClaimSource tenantClaimSource() {
        return new ClaimsTenantSource();
    }

    @Configuration(proxyBeanMethods = false)
    @ConditionalOnClass(name = "org.apache.kafka.clients.consumer.KafkaConsumer")
    @ConditionalOnProperty(name = "KAFKA_BROKERS")
    static class KeyRotationConfiguration {

        @Bean
        @ConditionalOnMissingBean
        public KeyRotationWatcher keyRotationWatcher(Environment environment, IJwksClientPort keys) {
            return new KeyRotationWatcher(
                    environment.getRequiredProperty("KAFKA_BROKERS"),
                    environment.getProperty("AUTH_ROTATION_TOPIC", KeyRotationWatcher.DEFAULT_TOPIC),
                    keys);
        }
    }

    @Configuration(proxyBeanMethods = false)
    @ConditionalOnClass(name = "org.apache.kafka.clients.consumer.KafkaConsumer")
    @ConditionalOnExpression("'${AUTH_REVOCATION_BROKERS:${KAFKA_BROKERS:}}' != ''")
    static class AccessRevocationConfiguration {

        @Bean
        @ConditionalOnMissingBean
        public AccessRevocationWatcher accessRevocationWatcher(
                Environment environment, RevocationRegistry revocations, AuthConfig config, Clock clock) {
            String brokers = environment.getProperty("AUTH_REVOCATION_BROKERS", "");
            return new AccessRevocationWatcher(
                    brokers.isBlank() ? environment.getRequiredProperty("KAFKA_BROKERS") : brokers,
                    environment.getProperty("AUTH_REVOCATION_TOPIC", AccessRevocationWatcher.DEFAULT_TOPIC),
                    revocations,
                    config.revocationLookback(),
                    clock);
        }
    }

    @Configuration(proxyBeanMethods = false)
    @ConditionalOnWebApplication(type = ConditionalOnWebApplication.Type.SERVLET)
    static class AuthWebConfiguration implements WebMvcConfigurer {

        private final TokenVerifier verifier;
        private final RoutePolicy policy;

        AuthWebConfiguration(TokenVerifier verifier, RoutePolicy policy) {
            this.verifier = verifier;
            this.policy = policy;
        }

        @Override
        public void addInterceptors(InterceptorRegistry registry) {
            registry.addInterceptor(new AuthInterceptor(verifier, policy)).order(AUTH_INTERCEPTOR_ORDER);
        }
    }
}
