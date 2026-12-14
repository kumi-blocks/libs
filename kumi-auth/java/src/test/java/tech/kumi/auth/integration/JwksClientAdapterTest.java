package tech.kumi.auth.integration;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.net.http.HttpClient;
import java.nio.charset.StandardCharsets;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneId;
import java.time.ZoneOffset;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import tech.kumi.auth.exception.KeysUnavailableException;
import tech.kumi.auth.exception.UnknownKeyException;
import tech.kumi.auth.integration.jwks.JwksClientAdapter;
import tech.kumi.auth.support.TestIssuer;

class JwksClientAdapterTest {

    private final AtomicReference<String> body = new AtomicReference<>();
    private final AtomicInteger status = new AtomicInteger(200);
    private final AtomicInteger hits = new AtomicInteger();
    private final MutableClock clock = new MutableClock(Instant.parse("2026-12-14T12:00:00Z"));
    private HttpServer server;
    private JwksClientAdapter adapter;

    @BeforeEach
    void startServer() throws IOException {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/jwks", exchange -> {
            hits.incrementAndGet();
            byte[] response = body.get().getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(status.get(), response.length);
            try (OutputStream out = exchange.getResponseBody()) {
                out.write(response);
            }
        });
        server.start();
        adapter = new JwksClientAdapter(
                "http://127.0.0.1:" + server.getAddress().getPort() + "/jwks",
                HttpClient.newHttpClient(),
                clock,
                Duration.ofMinutes(10),
                Duration.ofSeconds(30));
    }

    @AfterEach
    void stopServer() {
        server.stop(0);
    }

    @Test
    void fetchesLazilyAndCachesTheKeys() {
        body.set(new TestIssuer("k1").buildJwks());

        assertThat(adapter.findKey("k1", "EdDSA")).isNotNull();
        assertThat(adapter.findKey("k1", "EdDSA")).isNotNull();
        assertThat(hits).hasValue(1);
        assertThatThrownBy(() -> adapter.findKey("k1", "ES256")).isInstanceOf(UnknownKeyException.class);
        assertThatThrownBy(() -> adapter.findKey("", "EdDSA")).isInstanceOf(UnknownKeyException.class);
    }

    @Test
    void unknownKidRefreshesAtMostOncePerMinWait() {
        body.set(new TestIssuer("k1").buildJwks());
        adapter.findKey("k1", "EdDSA");
        body.set(new TestIssuer("k2").buildJwks());

        assertThatThrownBy(() -> adapter.findKey("k2", "EdDSA")).isInstanceOf(UnknownKeyException.class);
        assertThat(hits).hasValue(1);

        clock.advance(Duration.ofSeconds(30));
        assertThat(adapter.findKey("k2", "EdDSA")).isNotNull();
        assertThat(hits).hasValue(2);
    }

    @Test
    void keepsTheOldKeysWhenARefreshFails() {
        body.set(new TestIssuer("k1").buildJwks());
        adapter.findKey("k1", "EdDSA");
        status.set(500);

        clock.advance(Duration.ofMinutes(11));

        assertThat(adapter.findKey("k1", "EdDSA")).isNotNull();
        assertThat(hits).hasValue(2);
    }

    @Test
    void neverFetchedIsUnavailableAndRetriesAfterOneSecond() {
        status.set(503);
        body.set("{}");

        assertThatThrownBy(() -> adapter.findKey("k1", "EdDSA")).isInstanceOf(KeysUnavailableException.class);
        assertThatThrownBy(() -> adapter.findKey("k1", "EdDSA")).isInstanceOf(KeysUnavailableException.class);
        assertThat(hits).hasValue(1);

        status.set(200);
        body.set(new TestIssuer("k1").buildJwks());
        clock.advance(Duration.ofSeconds(1));
        assertThat(adapter.findKey("k1", "EdDSA")).isNotNull();
    }

    @Test
    void invalidateDropsTheCache() {
        body.set(new TestIssuer("k1").buildJwks());
        adapter.findKey("k1", "EdDSA");
        body.set(new TestIssuer("k2").buildJwks());

        adapter.invalidate();

        assertThat(adapter.findKey("k2", "EdDSA")).isNotNull();
        assertThat(hits).hasValue(2);
    }

    @Test
    void malformedJwksIsUnavailable() {
        body.set("{\"nokeys\":true}");

        assertThatThrownBy(() -> adapter.findKey("k1", "EdDSA")).isInstanceOf(KeysUnavailableException.class);
    }

    private static final class MutableClock extends Clock {

        private Instant now;

        private MutableClock(Instant now) {
            this.now = now;
        }

        void advance(Duration duration) {
            now = now.plus(duration);
        }

        @Override
        public ZoneId getZone() {
            return ZoneOffset.UTC;
        }

        @Override
        public Clock withZone(ZoneId zone) {
            return this;
        }

        @Override
        public Instant instant() {
            return now;
        }
    }
}
