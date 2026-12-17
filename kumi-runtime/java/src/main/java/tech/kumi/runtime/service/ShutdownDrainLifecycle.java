package tech.kumi.runtime.service;

import java.time.Duration;
import lombok.RequiredArgsConstructor;
import lombok.extern.slf4j.Slf4j;
import org.springframework.context.SmartLifecycle;

@Slf4j
@RequiredArgsConstructor
public class ShutdownDrainLifecycle implements SmartLifecycle {

    private final AdminServer adminServer;
    private final Duration drainDelay;
    private volatile boolean running;

    @Override
    public void start() {
        running = true;
    }

    @Override
    public void stop() {
        log.info("[c=ShutdownDrainLifecycle][m=stop] Shutdown requested - drainDelay={}", drainDelay);
        adminServer.startDraining();
        if (drainDelay.isPositive()) {
            try {
                Thread.sleep(drainDelay);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        }
        running = false;
    }

    @Override
    public boolean isRunning() {
        return running;
    }

    @Override
    public int getPhase() {
        return Integer.MAX_VALUE;
    }
}
