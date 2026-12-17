package tech.kumi.auth.integration.jwks;

import java.io.IOException;
import java.io.InputStream;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.security.PublicKey;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.List;
import java.util.Optional;
import lombok.extern.slf4j.Slf4j;
import tech.kumi.auth.entity.SigningKey;
import tech.kumi.auth.exception.KeysUnavailableException;
import tech.kumi.auth.exception.UnknownKeyException;

@Slf4j
public class JwksClientAdapter implements IJwksClientPort {

    private static final Duration FIRST_FETCH_RETRY_WAIT = Duration.ofSeconds(1);
    private static final Duration REQUEST_TIMEOUT = Duration.ofSeconds(5);
    private static final int MAX_JWKS_BYTES = 1 << 20;

    private final URI url;
    private final HttpClient client;
    private final Clock clock;
    private final Duration refreshEvery;
    private final Duration minWait;

    private List<SigningKey> keys = List.of();
    private Instant fetchedAt;
    private Instant triedAt;
    private Exception lastError;

    public JwksClientAdapter(String url, HttpClient client, Clock clock, Duration refreshEvery, Duration minWait) {
        this.url = URI.create(url);
        this.client = client;
        this.clock = clock;
        this.refreshEvery = refreshEvery;
        this.minWait = minWait;
    }

    @Override
    public synchronized PublicKey findKey(String kid, String algorithm) {
        Instant now = clock.instant();
        boolean stale = fetchedAt == null || Duration.between(fetchedAt, now).compareTo(refreshEvery) >= 0;
        if (stale && canRetry(now)) {
            refreshKeys(now);
        }
        Optional<SigningKey> key = selectKey(kid, algorithm);
        if (key.isEmpty() && canRetry(now)) {
            refreshKeys(now);
            key = selectKey(kid, algorithm);
        }
        if (key.isEmpty() && fetchedAt == null) {
            throw new KeysUnavailableException("token signing keys are unavailable", lastError);
        }
        return key.map(SigningKey::publicKey)
                .orElseThrow(() -> new UnknownKeyException("unknown signing key \"" + kid + "\" and alg " + algorithm));
    }

    @Override
    public synchronized void invalidate() {
        keys = List.of();
        fetchedAt = null;
        triedAt = null;
        log.info("[c=JwksClientAdapter][m=invalidate] JWKS cache dropped - url={}", url);
    }

    private Optional<SigningKey> selectKey(String kid, String algorithm) {
        if (kid == null || kid.isEmpty()) {
            return Optional.empty();
        }
        return keys.stream().filter(key -> key.matches(kid, algorithm)).findFirst();
    }

    private boolean canRetry(Instant now) {
        Duration wait =
                fetchedAt == null && FIRST_FETCH_RETRY_WAIT.compareTo(minWait) < 0 ? FIRST_FETCH_RETRY_WAIT : minWait;
        return triedAt == null || Duration.between(triedAt, now).compareTo(wait) >= 0;
    }

    private void refreshKeys(Instant now) {
        triedAt = now;
        try {
            keys = fetchKeys();
            fetchedAt = now;
            lastError = null;
        } catch (IOException | RuntimeException e) {
            lastError = e;
            log.warn("[c=JwksClientAdapter][m=refreshKeys] JWKS fetch failed - url={}, error={}", url, e.getMessage());
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            lastError = e;
        }
    }

    private List<SigningKey> fetchKeys() throws IOException, InterruptedException {
        HttpRequest request = HttpRequest.newBuilder(url)
                .timeout(REQUEST_TIMEOUT)
                .header("Accept", "application/json")
                .GET()
                .build();
        HttpResponse<InputStream> response = client.send(request, HttpResponse.BodyHandlers.ofInputStream());
        try (InputStream body = response.body()) {
            if (response.statusCode() != 200) {
                throw new IOException("fetch jwks: status " + response.statusCode());
            }
            byte[] raw = body.readNBytes(MAX_JWKS_BYTES);
            return JwksParser.parseKeys(new String(raw, StandardCharsets.UTF_8));
        }
    }
}
