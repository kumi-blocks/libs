package tech.kumi.events.service;

import java.time.Duration;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import lombok.extern.slf4j.Slf4j;
import org.springframework.context.SmartLifecycle;
import tech.kumi.tenancy.entity.Tenant;

@Slf4j
public class OutboxRelayWorker implements SmartLifecycle {

    public static final Duration DEFAULT_POLL_INTERVAL = Duration.ofSeconds(1);
    public static final Duration DEFAULT_DRAIN_TIMEOUT = Duration.ofSeconds(15);

    private final OutboxRelayService relayService;
    private final IRelayTenantSource tenantSource;
    private final Duration pollInterval;
    private final Duration drainTimeout;
    private final boolean autoStartup;

    private volatile boolean running;
    private CountDownLatch stopSignal = new CountDownLatch(0);
    private Thread thread;

    public OutboxRelayWorker(
            OutboxRelayService relayService,
            IRelayTenantSource tenantSource,
            Duration pollInterval,
            Duration drainTimeout,
            boolean autoStartup) {
        this.relayService = relayService;
        this.tenantSource = tenantSource;
        this.pollInterval = pollInterval;
        this.drainTimeout = drainTimeout;
        this.autoStartup = autoStartup;
    }

    public void runOnce() {
        for (Tenant tenant : tenantSource.listTenants()) {
            try {
                relayService.relayPending(tenant, () -> running || Thread.currentThread() != thread);
            } catch (RuntimeException e) {
                log.error(
                        "[c=OutboxRelayWorker][m=runOnce] Relay failed - tenantId={}, schema={}",
                        tenant.id(),
                        tenant.schema(),
                        e);
            }
        }
    }

    @Override
    public synchronized void start() {
        if (running) {
            return;
        }
        running = true;
        stopSignal = new CountDownLatch(1);
        CountDownLatch signal = stopSignal;
        thread = Thread.ofPlatform().name("kumi-outbox-relay").start(() -> runLoop(signal));
        log.info("[c=OutboxRelayWorker][m=start] Outbox relay started - pollInterval={}", pollInterval);
    }

    @Override
    public synchronized void stop() {
        if (!running) {
            return;
        }
        running = false;
        stopSignal.countDown();
        try {
            thread.join(drainTimeout);
            if (thread.isAlive()) {
                thread.interrupt();
                thread.join(drainTimeout);
            }
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
        log.info("[c=OutboxRelayWorker][m=stop] Outbox relay stopped");
    }

    @Override
    public boolean isRunning() {
        return running;
    }

    @Override
    public boolean isAutoStartup() {
        return autoStartup;
    }

    private void runLoop(CountDownLatch signal) {
        while (running) {
            runOnce();
            try {
                if (signal.await(pollInterval.toMillis(), TimeUnit.MILLISECONDS)) {
                    return;
                }
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return;
            }
        }
    }
}
