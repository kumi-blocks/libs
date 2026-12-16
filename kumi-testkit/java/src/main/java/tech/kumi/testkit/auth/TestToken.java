package tech.kumi.testkit.auth;

import java.time.Instant;
import java.util.List;
import lombok.AllArgsConstructor;
import lombok.Builder;
import lombok.Data;
import lombok.NoArgsConstructor;

@Data
@Builder
@NoArgsConstructor
@AllArgsConstructor
public class TestToken {

    private String tenantId;
    private List<String> scopes;
    private String subject;
    private String clientId;
    private String issuer;
    private String audience;
    private Instant issuedAt;
    private Instant expiresAt;
}
