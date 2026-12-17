package tech.kumi.core.money;

import tools.jackson.core.JsonParser;
import tools.jackson.databind.DeserializationContext;
import tools.jackson.databind.JsonNode;
import tools.jackson.databind.ValueDeserializer;

public class MoneyJsonDeserializer extends ValueDeserializer<Money> {

    @Override
    public Money deserialize(JsonParser parser, DeserializationContext context) {
        JsonNode node = context.readTree(parser);
        JsonNode amount = node.get("amount");
        if (amount == null || !amount.isString()) {
            throw new MoneyException(
                    MoneyErrorEnum.INVALID_AMOUNT, "amount must be a JSON string of an integer in minor units");
        }
        JsonNode asset = node.get("asset");
        return Money.parse(amount.asString(), asset == null || !asset.isString() ? "" : asset.asString());
    }
}
