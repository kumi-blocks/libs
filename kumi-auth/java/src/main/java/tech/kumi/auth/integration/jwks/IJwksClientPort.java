package tech.kumi.auth.integration.jwks;

import java.security.PublicKey;

public interface IJwksClientPort {

    PublicKey findKey(String kid, String algorithm);

    void invalidate();
}
