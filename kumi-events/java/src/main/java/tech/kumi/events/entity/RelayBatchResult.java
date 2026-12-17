package tech.kumi.events.entity;

import java.util.List;

public record RelayBatchResult(int fetched, List<String> failures) {}
