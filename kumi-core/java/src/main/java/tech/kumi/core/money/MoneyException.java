package tech.kumi.core.money;

import lombok.Getter;

@Getter
public class MoneyException extends RuntimeException {

    private final MoneyErrorEnum reason;

    public MoneyException(MoneyErrorEnum reason, String message) {
        super("money: " + reason.name().toLowerCase() + ": " + message);
        this.reason = reason;
    }
}
