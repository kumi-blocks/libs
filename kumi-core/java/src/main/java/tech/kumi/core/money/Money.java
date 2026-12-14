package tech.kumi.core.money;

import java.util.regex.Pattern;
import tools.jackson.databind.annotation.JsonDeserialize;
import tools.jackson.databind.annotation.JsonSerialize;

@JsonSerialize(using = MoneyJsonSerializer.class)
@JsonDeserialize(using = MoneyJsonDeserializer.class)
public record Money(long amount, String asset) {

    private static final Pattern ASSET_PATTERN = Pattern.compile("^[A-Z][A-Z0-9]{1,15}$");
    private static final Pattern AMOUNT_PATTERN = Pattern.compile("^-?(0|[1-9][0-9]*)$");

    public Money {
        requireAsset(asset);
    }

    public static Money parse(String amount, String asset) {
        requireAsset(asset);
        if (amount == null || !AMOUNT_PATTERN.matcher(amount).matches() || "-0".equals(amount)) {
            throw new MoneyException(MoneyErrorEnum.INVALID_AMOUNT, "\"" + amount + "\"");
        }
        try {
            return new Money(Long.parseLong(amount), asset);
        } catch (NumberFormatException e) {
            throw new MoneyException(MoneyErrorEnum.OVERFLOW, "\"" + amount + "\"");
        }
    }

    public static Money createZero(String asset) {
        return new Money(0, asset);
    }

    public Money add(Money other) {
        requireSameAsset(other);
        try {
            return new Money(Math.addExact(amount, other.amount), asset);
        } catch (ArithmeticException e) {
            throw new MoneyException(MoneyErrorEnum.OVERFLOW, amount + " + " + other.amount);
        }
    }

    public Money subtract(Money other) {
        return add(other.negate());
    }

    public Money negate() {
        if (amount == Long.MIN_VALUE) {
            throw new MoneyException(MoneyErrorEnum.OVERFLOW, "cannot negate " + amount);
        }
        return new Money(-amount, asset);
    }

    public int compare(Money other) {
        requireSameAsset(other);
        return Long.compare(amount, other.amount);
    }

    public boolean isZero() {
        return amount == 0;
    }

    public boolean isNegative() {
        return amount < 0;
    }

    public boolean isPositive() {
        return amount > 0;
    }

    @Override
    public String toString() {
        return amount + " " + asset;
    }

    private void requireSameAsset(Money other) {
        if (!asset.equals(other.asset)) {
            throw new MoneyException(MoneyErrorEnum.ASSET_MISMATCH, asset + " vs " + other.asset);
        }
    }

    private static void requireAsset(String asset) {
        if (asset == null || !ASSET_PATTERN.matcher(asset).matches()) {
            throw new MoneyException(MoneyErrorEnum.INVALID_ASSET, "\"" + asset + "\"");
        }
    }
}
