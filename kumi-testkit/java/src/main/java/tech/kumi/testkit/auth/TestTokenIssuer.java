package tech.kumi.testkit.auth;

import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.KeyPair;
import java.security.KeyPairGenerator;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.security.Signature;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.Arrays;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.springframework.test.context.DynamicPropertyRegistry;
import tools.jackson.databind.json.JsonMapper;

public class TestTokenIssuer implements AutoCloseable {

    public static final String ISSUER_URL = "https://issuer.kumi.test";
    public static final String AUDIENCE = "kumi-test";

    private static final JsonMapper MAPPER = JsonMapper.builder().build();

    private final KeyPair keys;
    private final String keyId;
    private final Clock clock;
    private HttpServer server;

    public TestTokenIssuer() {
        this(null, Clock.systemUTC());
    }

    public TestTokenIssuer(String keyId, Clock clock) {
        try {
            this.keys = KeyPairGenerator.getInstance("Ed25519").generateKeyPair();
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(e);
        }
        this.keyId = keyId == null || keyId.isBlank() ? buildKeyId(readPublicKey()) : keyId;
        this.clock = clock;
    }

    public static String buildKeyId(byte[] publicKey) {
        try {
            byte[] digest = MessageDigest.getInstance("SHA-256").digest(publicKey);
            return "authtest-" + encodeSegment(digest).substring(0, 16);
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }

    public String getKeyId() {
        return keyId;
    }

    public String buildJwks() {
        Map<String, String> key = Map.of(
                "kty",
                "OKP",
                "crv",
                "Ed25519",
                "use",
                "sig",
                "alg",
                "EdDSA",
                "kid",
                keyId,
                "x",
                encodeSegment(readPublicKey()));
        return MAPPER.writeValueAsString(Map.of("keys", List.of(key)));
    }

    public String signToken(String tenantId, String... scopes) {
        return signToken(
                TestToken.builder().tenantId(tenantId).scopes(List.of(scopes)).build());
    }

    public String signToken(TestToken token) {
        Instant now = clock.instant();
        Map<String, Object> claims = new LinkedHashMap<>();
        claims.put("iss", token.getIssuer() == null ? ISSUER_URL : token.getIssuer());
        claims.put("aud", List.of(token.getAudience() == null ? AUDIENCE : token.getAudience()));
        claims.put("sub", token.getSubject() == null ? "authtest" : token.getSubject());
        claims.put("client_id", token.getClientId() == null ? "authtest" : token.getClientId());
        if (token.getTenantId() != null) {
            claims.put("tid", token.getTenantId());
        }
        claims.put("scope", String.join(" ", token.getScopes() == null ? List.of() : token.getScopes()));
        claims.put("iat", (token.getIssuedAt() == null ? now : token.getIssuedAt()).getEpochSecond());
        Instant expiresAt = token.getExpiresAt() == null ? now.plus(Duration.ofHours(1)) : token.getExpiresAt();
        claims.put("exp", expiresAt.getEpochSecond());
        return signClaims(claims);
    }

    public String buildAuthorization(String tenantId, String... scopes) {
        return "Bearer " + signToken(tenantId, scopes);
    }

    public synchronized String startJwksServer() {
        if (server == null) {
            try {
                server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
            } catch (IOException e) {
                throw new IllegalStateException("start jwks server", e);
            }
            server.createContext("/.well-known/jwks.json", exchange -> {
                byte[] body = buildJwks().getBytes(StandardCharsets.UTF_8);
                exchange.getResponseHeaders().set("Content-Type", "application/json");
                exchange.sendResponseHeaders(200, body.length);
                try (OutputStream out = exchange.getResponseBody()) {
                    out.write(body);
                }
            });
            server.start();
        }
        return "http://127.0.0.1:" + server.getAddress().getPort() + "/.well-known/jwks.json";
    }

    public void registerAuthProperties(DynamicPropertyRegistry registry) {
        String url = startJwksServer();
        registry.add("AUTH_JWKS_URL", () -> url);
        registry.add("AUTH_ISSUER", () -> ISSUER_URL);
        registry.add("AUTH_AUDIENCE", () -> AUDIENCE);
        registry.add("AUTH_JWKS_MIN_REFRESH_WAIT", () -> "0s");
    }

    @Override
    public synchronized void close() {
        if (server != null) {
            server.stop(0);
            server = null;
        }
    }

    private byte[] readPublicKey() {
        byte[] encoded = keys.getPublic().getEncoded();
        return Arrays.copyOfRange(encoded, encoded.length - 32, encoded.length);
    }

    private String signClaims(Map<String, Object> claims) {
        String header = encodeSegment(MAPPER.writeValueAsBytes(Map.of("alg", "EdDSA", "kid", keyId, "typ", "JWT")));
        String payload = encodeSegment(MAPPER.writeValueAsBytes(claims));
        try {
            Signature signer = Signature.getInstance("Ed25519");
            signer.initSign(keys.getPrivate());
            signer.update((header + "." + payload).getBytes(StandardCharsets.US_ASCII));
            return header + "." + payload + "." + encodeSegment(signer.sign());
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(e);
        }
    }

    private static String encodeSegment(byte[] value) {
        return Base64.getUrlEncoder().withoutPadding().encodeToString(value);
    }
}
