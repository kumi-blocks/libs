package tech.kumi.auth.exception;

public class AuthConfigException extends IllegalStateException {

    public AuthConfigException(String message) {
        super("auth: " + message);
    }
}
