package tech.kumi.store.entity;

public record IdempotencyKey(String operation, String key, byte[] requestHash) {}
