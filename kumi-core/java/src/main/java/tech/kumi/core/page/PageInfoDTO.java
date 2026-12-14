package tech.kumi.core.page;

import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonProperty;
import com.fasterxml.jackson.annotation.JsonPropertyOrder;
import lombok.Builder;

@Builder
@JsonPropertyOrder({"next_cursor", "has_more"})
public record PageInfoDTO(
        @JsonProperty("next_cursor") @JsonInclude(JsonInclude.Include.NON_NULL)
        String nextCursor,

        @JsonProperty("has_more") boolean hasMore) {}
