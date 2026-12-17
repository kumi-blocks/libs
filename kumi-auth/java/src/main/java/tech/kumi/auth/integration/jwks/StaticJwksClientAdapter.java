package tech.kumi.auth.integration.jwks;

import java.security.PublicKey;
import java.util.List;
import tech.kumi.auth.entity.SigningKey;
import tech.kumi.auth.exception.UnknownKeyException;

public class StaticJwksClientAdapter implements IJwksClientPort {

    private final List<SigningKey> keys;

    public StaticJwksClientAdapter(String jwksJson) {
        this.keys = JwksParser.parseKeys(jwksJson);
    }

    @Override
    public PublicKey findKey(String kid, String algorithm) {
        return keys.stream()
                .filter(key -> key.matches(kid, algorithm))
                .findFirst()
                .map(SigningKey::publicKey)
                .orElseThrow(() -> new UnknownKeyException("unknown signing key \"" + kid + "\" and alg " + algorithm));
    }

    @Override
    public void invalidate() {}
}
