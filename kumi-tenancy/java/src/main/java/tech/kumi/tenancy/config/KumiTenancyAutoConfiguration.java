package tech.kumi.tenancy.config;

import org.springframework.beans.factory.ObjectProvider;
import org.springframework.boot.autoconfigure.AutoConfiguration;
import org.springframework.boot.autoconfigure.condition.ConditionalOnMissingBean;
import org.springframework.boot.autoconfigure.condition.ConditionalOnWebApplication;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.core.Ordered;
import org.springframework.core.env.Environment;
import org.springframework.web.servlet.config.annotation.InterceptorRegistry;
import org.springframework.web.servlet.config.annotation.WebMvcConfigurer;
import tech.kumi.core.config.KumiCoreAutoConfiguration;
import tech.kumi.tenancy.api.interceptor.ITenantClaimSource;
import tech.kumi.tenancy.api.interceptor.TenantInterceptor;
import tech.kumi.tenancy.entity.TenancyConfig;
import tech.kumi.tenancy.service.EventTenantService;
import tech.kumi.tenancy.service.ITenantResolver;
import tech.kumi.tenancy.service.StaticTenantResolver;
import tech.kumi.tenancy.service.TenantClaimService;

@AutoConfiguration(after = KumiCoreAutoConfiguration.class)
public class KumiTenancyAutoConfiguration {

    public static final int TENANT_INTERCEPTOR_ORDER = Ordered.HIGHEST_PRECEDENCE + 100;

    @Bean
    @ConditionalOnMissingBean
    public TenancyConfig tenancyConfig(Environment environment) {
        return TenancyConfig.readConfig(environment::getProperty);
    }

    @Bean
    @ConditionalOnMissingBean(ITenantResolver.class)
    public StaticTenantResolver staticTenantResolver(TenancyConfig tenancyConfig) {
        return new StaticTenantResolver(tenancyConfig);
    }

    @Bean
    @ConditionalOnMissingBean
    public TenantClaimService tenantClaimService(ITenantResolver resolver) {
        return new TenantClaimService(resolver);
    }

    @Bean
    @ConditionalOnMissingBean
    public EventTenantService eventTenantService(ITenantResolver resolver) {
        return new EventTenantService(resolver);
    }

    @Configuration(proxyBeanMethods = false)
    @ConditionalOnWebApplication(type = ConditionalOnWebApplication.Type.SERVLET)
    static class TenantWebConfiguration implements WebMvcConfigurer {

        private final TenantClaimService claimService;
        private final ObjectProvider<ITenantClaimSource> claimSource;

        TenantWebConfiguration(TenantClaimService claimService, ObjectProvider<ITenantClaimSource> claimSource) {
            this.claimService = claimService;
            this.claimSource = claimSource;
        }

        @Override
        public void addInterceptors(InterceptorRegistry registry) {
            claimSource.ifAvailable(source -> registry.addInterceptor(new TenantInterceptor(claimService, source))
                    .order(TENANT_INTERCEPTOR_ORDER));
        }
    }
}
