package tech.kumi.core.money;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.catchThrowable;
import static org.assertj.core.api.Assertions.catchThrowableOfType;

import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import tech.kumi.core.support.ConformanceFile;
import tools.jackson.databind.json.JsonMapper;

class MoneyConformanceTest {

    private static final ConformanceFile FILE = ConformanceFile.read("money.yaml");
    private static final JsonMapper MAPPER = JsonMapper.builder().build();

    @Test
    void parseFollowsTheCases() {
        for (Map<String, Object> c : FILE.readCases("parse")) {
            String amount = (String) c.get("amount");
            String asset = (String) c.get("asset");
            if ((Boolean) c.get("ok")) {
                assertThat(Money.parse(amount, asset).amount()).as(amount).isEqualTo(toLong(c.get("value")));
            } else {
                MoneyException error = catchThrowableOfType(MoneyException.class, () -> Money.parse(amount, asset));
                assertThat(error.getReason()).as(amount + " " + asset).isEqualTo(toReason(c.get("error")));
            }
        }
    }

    @Test
    @SuppressWarnings("unchecked")
    void addFollowsTheCases() {
        for (Map<String, Object> c : FILE.readCases("add")) {
            List<Object> a = (List<Object>) c.get("a");
            List<Object> b = (List<Object>) c.get("b");
            Money left = new Money(toLong(a.get(0)), (String) a.get(1));
            Money right = new Money(toLong(b.get(0)), (String) b.get(1));
            if ((Boolean) c.get("ok")) {
                assertThat(left.add(right).amount()).isEqualTo(toLong(c.get("value")));
            } else {
                MoneyException error = catchThrowableOfType(MoneyException.class, () -> left.add(right));
                assertThat(error.getReason()).isEqualTo(toReason(c.get("error")));
            }
        }
    }

    @Test
    void jsonDecodeFollowsTheCases() {
        for (Map<String, Object> c : FILE.readCases("json_decode")) {
            String json = (String) c.get("json");
            if ((Boolean) c.get("ok")) {
                Money money = MAPPER.readValue(json, Money.class);
                assertThat(money).isEqualTo(new Money(toLong(c.get("value")), (String) c.get("asset")));
            } else {
                Throwable error = catchThrowable(() -> MAPPER.readValue(json, Money.class));
                assertThat(findMoneyException(error).getReason()).as(json).isEqualTo(toReason(c.get("error")));
            }
        }
    }

    @Test
    void jsonEncodeFollowsTheCases() {
        for (Map<String, Object> c : FILE.readCases("json_encode")) {
            Money money = new Money(toLong(c.get("value")), (String) c.get("asset"));
            assertThat(MAPPER.writeValueAsString(money)).isEqualTo(c.get("json"));
        }
    }

    @Test
    void arithmeticHelpers() {
        Money ten = new Money(10, "BRL");
        Money three = new Money(3, "BRL");

        assertThat(ten.subtract(three)).isEqualTo(new Money(7, "BRL"));
        assertThat(ten.compare(three)).isPositive();
        assertThat(Money.createZero("BRL").isZero()).isTrue();
        assertThat(three.negate().isNegative()).isTrue();
        assertThat(ten.isPositive()).isTrue();
        assertThat(ten).hasToString("10 BRL");
        assertThatThrownBy(() -> new Money(Long.MIN_VALUE, "BRL").negate()).isInstanceOf(MoneyException.class);
        assertThatThrownBy(() -> ten.compare(new Money(1, "USD"))).isInstanceOf(MoneyException.class);
    }

    private static MoneyException findMoneyException(Throwable error) {
        for (Throwable current = error; current != null; current = current.getCause()) {
            if (current instanceof MoneyException money) {
                return money;
            }
        }
        throw new AssertionError("no MoneyException in " + error);
    }

    private static long toLong(Object value) {
        return ((Number) value).longValue();
    }

    private static MoneyErrorEnum toReason(Object value) {
        return MoneyErrorEnum.valueOf(((String) value).toUpperCase());
    }
}
