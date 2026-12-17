package tech.kumi.runtime.service;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;
import java.util.List;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

class AdminServerTest {

    private final HttpClient client = HttpClient.newHttpClient();
    private AdminServer server;

    @AfterEach
    void stopServer() {
        server.stop();
        assertThat(server.isRunning()).isFalse();
    }

    @Test
    void healthzAlwaysAnswersOk() throws Exception {
        server = startServer(List.of());

        HttpResponse<String> response = fetch("/healthz");

        assertThat(response.statusCode()).isEqualTo(200);
        assertThat(response.body()).isEqualTo("{\"status\":\"ok\"}");
        assertThat(response.headers().firstValue("Content-Type")).contains("application/json");
    }

    @Test
    void readyzRunsEveryCheck() throws Exception {
        server = startServer(
                List.of(buildCheck("postgres", null), buildCheck("kafka", new IllegalStateException("broker down"))));

        HttpResponse<String> response = fetch("/readyz");

        assertThat(response.statusCode()).isEqualTo(503);
        assertThat(response.body())
                .contains("\"status\":\"not_ready\"")
                .contains("\"kafka\":\"broker down\"")
                .contains("\"postgres\":\"ok\"");
    }

    @Test
    void readyzIsReadyWhenChecksPass() throws Exception {
        server = startServer(List.of(buildCheck("postgres", null)));

        HttpResponse<String> response = fetch("/readyz");

        assertThat(response.statusCode()).isEqualTo(200);
        assertThat(response.body()).contains("\"status\":\"ready\"");
    }

    @Test
    void slowCheckTimesOut() throws Exception {
        IReadinessCheck slow = new IReadinessCheck() {
            @Override
            public String getName() {
                return "slow";
            }

            @Override
            public void check() throws InterruptedException {
                Thread.sleep(Duration.ofSeconds(5));
            }
        };
        server = startServer(List.of(slow));

        HttpResponse<String> response = fetch("/readyz");

        assertThat(response.statusCode()).isEqualTo(503);
        assertThat(response.body()).contains("\"slow\":\"timeout\"");
    }

    @Test
    void drainingFailsReadinessButNotHealth() throws Exception {
        server = startServer(List.of());
        ShutdownDrainLifecycle drain = new ShutdownDrainLifecycle(server, Duration.ofMillis(10));
        drain.start();
        assertThat(drain.isRunning()).isTrue();
        assertThat(drain.getPhase()).isEqualTo(Integer.MAX_VALUE);

        drain.stop();

        assertThat(drain.isRunning()).isFalse();
        assertThat(server.isDraining()).isTrue();
        assertThat(fetch("/readyz").body()).isEqualTo("{\"status\":\"draining\"}");
        assertThat(fetch("/healthz").statusCode()).isEqualTo(200);
    }

    private AdminServer startServer(List<IReadinessCheck> checks) {
        AdminServer admin = new AdminServer(new InetSocketAddress("127.0.0.1", 0), checks);
        admin.start();
        assertThat(admin.isRunning()).isTrue();
        assertThat(admin.getPhase()).isEqualTo(AdminServer.PHASE);
        return admin;
    }

    private HttpResponse<String> fetch(String path) throws IOException, InterruptedException {
        URI uri = URI.create("http://127.0.0.1:" + server.readPort() + path);
        return client.send(HttpRequest.newBuilder(uri).GET().build(), HttpResponse.BodyHandlers.ofString());
    }

    private static IReadinessCheck buildCheck(String name, RuntimeException failure) {
        return new IReadinessCheck() {
            @Override
            public String getName() {
                return name;
            }

            @Override
            public void check() {
                if (failure != null) {
                    throw failure;
                }
            }
        };
    }
}
