package tech.kumi.tenancy.service;

import java.util.UUID;
import tech.kumi.tenancy.entity.Tenant;

public interface ITenantResolver {

    Tenant resolve(UUID tenantId);
}
