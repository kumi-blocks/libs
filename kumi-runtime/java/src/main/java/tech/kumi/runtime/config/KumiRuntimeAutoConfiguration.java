package tech.kumi.runtime.config;

import org.springframework.beans.factory.ObjectProvider;
import org.springframework.boot.autoconfigure.AutoConfiguration;
import org.springframework.boot.autoconfigure.condition.ConditionalOnMissingBean;
import org.springframework.context.annotation.Bean;
import org.springframework.core.env.Environment;
import tech.kumi.runtime.entity.RunModeEnum;
import tech.kumi.runtime.entity.RuntimeConfig;
import tech.kumi.runtime.service.AdminServer;
import tech.kumi.runtime.service.IReadinessCheck;
import tech.kumi.runtime.service.ShutdownDrainLifecycle;

@AutoConfiguration
public class KumiRuntimeAutoConfiguration {

    @Bean
    @ConditionalOnMissingBean
    public RuntimeConfig runtimeConfig(Environment environment) {
        return RuntimeConfig.readConfig(environment::getProperty);
    }

    @Bean
    public RunModeEnum runMode(RuntimeConfig runtimeConfig) {
        return runtimeConfig.runMode();
    }

    @Bean
    @ConditionalOnMissingBean
    public AdminServer adminServer(RuntimeConfig runtimeConfig, ObjectProvider<IReadinessCheck> checks) {
        return new AdminServer(
                RuntimeConfig.parseAddress(runtimeConfig.adminAddr()),
                checks.orderedStream().toList());
    }

    @Bean
    @ConditionalOnMissingBean
    public ShutdownDrainLifecycle shutdownDrainLifecycle(AdminServer adminServer, RuntimeConfig runtimeConfig) {
        return new ShutdownDrainLifecycle(adminServer, runtimeConfig.drainDelay());
    }
}
