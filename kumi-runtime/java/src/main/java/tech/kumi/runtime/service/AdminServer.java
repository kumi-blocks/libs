package tech.kumi.runtime.service;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import lombok.extern.slf4j.Slf4j;
import org.springframework.context.SmartLifecycle;
import tools.jackson.databind.json.JsonMapper;

@Slf4j
public class AdminServer implements SmartLifecycle {

    public static final int PHASE = Integer.MIN_VALUE + 1000;

    private static final long CHECK_TIMEOUT_MS = 2_000;
    private static final JsonMapper MAPPER = JsonMapper.builder().build();

    private final InetSocketAddress address;
    private final List<IReadinessCheck> checks;
    private final AtomicBoolean draining = new AtomicBoolean();
    private HttpServer server;
    private ExecutorService executor;

    public AdminServer(InetSocketAddress address, List<IReadinessCheck> checks) {
        this.address = address;
        this.checks = List.copyOf(checks);
    }

    @Override
    public synchronized void start() {
        try {
            server = HttpServer.create(address, 0);
        } catch (IOException e) {
            throw new IllegalStateException("runtime: start admin server on " + address, e);
        }
        executor = Executors.newVirtualThreadPerTaskExecutor();
        server.setExecutor(executor);
        server.createContext("/healthz", exchange -> writeJson(exchange, 200, Map.of("status", "ok")));
        server.createContext("/readyz", this::handleReadiness);
        server.start();
        log.info("[c=AdminServer][m=start] Admin server listening - port={}", readPort());
    }

    @Override
    public synchronized void stop() {
        if (server != null) {
            server.stop(0);
            executor.shutdownNow();
            server = null;
        }
    }

    @Override
    public synchronized boolean isRunning() {
        return server != null;
    }

    @Override
    public int getPhase() {
        return PHASE;
    }

    public void startDraining() {
        draining.set(true);
    }

    public boolean isDraining() {
        return draining.get();
    }

    public synchronized int readPort() {
        return server == null ? -1 : server.getAddress().getPort();
    }

    private void handleReadiness(HttpExchange exchange) throws IOException {
        if (draining.get()) {
            writeJson(exchange, 503, Map.of("status", "draining"));
            return;
        }
        Map<String, String> results = new TreeMap<>();
        boolean ready = true;
        for (IReadinessCheck check : checks) {
            String result = runCheck(check);
            ready &= "ok".equals(result);
            results.put(check.getName(), result);
        }
        writeJson(exchange, ready ? 200 : 503, Map.of("status", ready ? "ready" : "not_ready", "checks", results));
    }

    private String runCheck(IReadinessCheck check) {
        CompletableFuture<String> result = CompletableFuture.supplyAsync(
                () -> {
                    try {
                        check.check();
                        return "ok";
                    } catch (Exception e) {
                        return e.getMessage() == null ? e.getClass().getSimpleName() : e.getMessage();
                    }
                },
                executor);
        try {
            return result.get(CHECK_TIMEOUT_MS, TimeUnit.MILLISECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return "interrupted";
        } catch (Exception e) {
            result.cancel(true);
            return "timeout";
        }
    }

    private static void writeJson(HttpExchange exchange, int status, Object body) throws IOException {
        byte[] response = MAPPER.writeValueAsBytes(body);
        exchange.getResponseHeaders().set("Content-Type", "application/json");
        exchange.sendResponseHeaders(status, response.length);
        try (OutputStream out = exchange.getResponseBody()) {
            out.write(response);
        }
    }
}
