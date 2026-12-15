package tech.kumi.auth.entity;

import static org.assertj.core.api.Assertions.assertThat;

import java.security.KeyPairGenerator;
import java.security.interfaces.ECPublicKey;
import java.security.interfaces.RSAPublicKey;
import java.security.spec.ECGenParameterSpec;
import java.util.Base64;
import org.junit.jupiter.api.Test;
import tech.kumi.auth.integration.jwks.JwksParser;

class SigningKeyTest {

    @Test
    void rsaKeysNeedAtLeast2048Bits() throws Exception {
        KeyPairGenerator generator = KeyPairGenerator.getInstance("RSA");
        generator.initialize(1024);
        SigningKey weak =
                new SigningKey("k", "sig", "", "", generator.generateKeyPair().getPublic());
        generator.initialize(2048);
        SigningKey strong =
                new SigningKey("k", "sig", "", "", generator.generateKeyPair().getPublic());

        assertThat(weak.matches("k", "RS256")).isFalse();
        assertThat(strong.matches("k", "RS256")).isTrue();
        assertThat(strong.matches("k", "PS256")).isTrue();
        assertThat(strong.matches("k", "ES256")).isFalse();
    }

    @Test
    void jwksParserReadsRsaAndP384Keys() throws Exception {
        KeyPairGenerator rsaGenerator = KeyPairGenerator.getInstance("RSA");
        rsaGenerator.initialize(2048);
        RSAPublicKey rsa = (RSAPublicKey) rsaGenerator.generateKeyPair().getPublic();
        KeyPairGenerator ecGenerator = KeyPairGenerator.getInstance("EC");
        ecGenerator.initialize(new ECGenParameterSpec("secp384r1"));
        ECPublicKey ec = (ECPublicKey) ecGenerator.generateKeyPair().getPublic();
        String jwks = "{\"keys\":["
                + "{\"kty\":\"RSA\",\"kid\":\"rs\",\"use\":\"sig\",\"n\":\""
                + encode(rsa.getModulus().toByteArray())
                + "\",\"e\":\"" + encode(rsa.getPublicExponent().toByteArray()) + "\"},"
                + "{\"kty\":\"RSA\",\"kid\":\"enc\",\"use\":\"enc\",\"n\":\""
                + encode(rsa.getModulus().toByteArray())
                + "\",\"e\":\"AQAB\"},"
                + "{\"kty\":\"EC\",\"crv\":\"P-384\",\"kid\":\"ec\",\"x\":\""
                + encode(fit(ec.getW().getAffineX().toByteArray()))
                + "\",\"y\":\"" + encode(fit(ec.getW().getAffineY().toByteArray())) + "\"}]}";

        var keys = JwksParser.parseKeys(jwks);

        assertThat(keys).hasSize(3);
        assertThat(keys.get(0).matches("rs", "RS256")).isTrue();
        assertThat(keys.get(1).matches("enc", "RS256")).isFalse();
        assertThat(keys.get(2).matches("ec", "ES384")).isTrue();
        assertThat(keys.get(2).matches("ec", "ES256")).isFalse();
    }

    private static byte[] fit(byte[] value) {
        byte[] out = new byte[48];
        int length = Math.min(value.length, 48);
        System.arraycopy(value, value.length - length, out, 48 - length, length);
        return out;
    }

    private static String encode(byte[] value) {
        return Base64.getUrlEncoder().withoutPadding().encodeToString(value);
    }
}
