package tech.kumi.core.money;

import tools.jackson.core.JsonGenerator;
import tools.jackson.databind.SerializationContext;
import tools.jackson.databind.ValueSerializer;

public class MoneyJsonSerializer extends ValueSerializer<Money> {

    @Override
    public void serialize(Money value, JsonGenerator generator, SerializationContext context) {
        generator.writeStartObject();
        generator.writeStringProperty("amount", Long.toString(value.amount()));
        generator.writeStringProperty("asset", value.asset());
        generator.writeEndObject();
    }
}
