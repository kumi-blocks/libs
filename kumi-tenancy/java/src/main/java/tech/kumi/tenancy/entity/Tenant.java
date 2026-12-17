package tech.kumi.tenancy.entity;

import java.util.UUID;

public record Tenant(UUID id, String schema) {}
