package tech.kumi.runtime.service;

public interface IReadinessCheck {

    String getName();

    void check() throws Exception;
}
