package tech.kumi.tenancy.exception;

public class TenancyConfigException extends IllegalStateException {

    public TenancyConfigException(String message) {
        super("tenancy: " + message);
    }

    public TenancyConfigException(String message, Throwable cause) {
        super("tenancy: " + message, cause);
    }
}
