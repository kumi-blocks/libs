package tech.kumi.events.service;

import java.util.List;
import tech.kumi.tenancy.entity.Tenant;

public interface IRelayTenantSource {

    List<Tenant> listTenants();
}
