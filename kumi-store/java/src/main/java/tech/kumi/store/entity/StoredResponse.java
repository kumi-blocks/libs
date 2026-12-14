package tech.kumi.store.entity;

public record StoredResponse(byte[] requestHash, int status, byte[] body) {}
