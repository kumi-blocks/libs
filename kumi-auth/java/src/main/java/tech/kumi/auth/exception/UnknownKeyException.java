package tech.kumi.auth.exception;

public class UnknownKeyException extends RuntimeException {

    public UnknownKeyException(String message) {
        super(message);
    }
}
