package tech.kumi.events.support;

import java.io.IOException;
import java.net.ServerSocket;
import java.time.Duration;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutionException;
import org.apache.kafka.clients.admin.Admin;
import org.apache.kafka.clients.admin.AdminClientConfig;
import org.apache.kafka.clients.admin.NewTopic;
import org.apache.kafka.clients.consumer.OffsetAndMetadata;
import org.apache.kafka.common.TopicPartition;
import org.testcontainers.redpanda.RedpandaContainer;

public final class RestartableKafkaBroker implements AutoCloseable {

    private static final int KAFKA_PORT = 9092;
    private static final String REDPANDA_CONFIG = "/etc/redpanda/redpanda.yaml";
    private static final String INJECTED_MARKER = "# Injected by testcontainers";

    private final RedpandaContainer container;
    private final int hostPort;

    public RestartableKafkaBroker() {
        hostPort = findFreePort();
        container = new RedpandaContainer(KafkaTestBroker.IMAGE);
        container.setPortBindings(List.of(hostPort + ":" + KAFKA_PORT));
        container.start();
    }

    public String getBootstrapServers() {
        return "PLAINTEXT://" + container.getHost() + ":" + hostPort;
    }

    public void restartBroker(Duration downtime) {
        var docker = container.getDockerClient();
        docker.stopContainerCmd(container.getContainerId()).withTimeout(10).exec();
        try {
            Thread.sleep(downtime);
            docker.startContainerCmd(container.getContainerId()).exec();
            container.execInContainer(
                    "sh",
                    "-c",
                    "grep -q '" + INJECTED_MARKER + "' " + REDPANDA_CONFIG + " || echo '" + INJECTED_MARKER + "' >> "
                            + REDPANDA_CONFIG);
        } catch (IOException e) {
            throw new IllegalStateException("restart broker", e);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IllegalStateException(e);
        }
    }

    public void createTopic(String topic, int partitions) {
        try (Admin admin = createAdmin()) {
            admin.createTopics(List.of(
                            new NewTopic(topic, partitions, (short) 1), new NewTopic(topic + ".dlq", 1, (short) 1)))
                    .all()
                    .get();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IllegalStateException(e);
        } catch (ExecutionException e) {
            throw new IllegalStateException("create topic " + topic, e);
        }
    }

    public long readCommittedOffset(String group, String topic) {
        try (Admin admin = createAdmin()) {
            Map<TopicPartition, OffsetAndMetadata> offsets = admin.listConsumerGroupOffsets(group)
                    .partitionsToOffsetAndMetadata()
                    .get();
            return offsets.entrySet().stream()
                    .filter(entry -> entry.getKey().topic().equals(topic) && entry.getValue() != null)
                    .mapToLong(entry -> entry.getValue().offset())
                    .sum();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IllegalStateException(e);
        } catch (ExecutionException e) {
            return -1;
        }
    }

    @Override
    public void close() {
        container.stop();
    }

    private Admin createAdmin() {
        return Admin.create(Map.of(
                AdminClientConfig.BOOTSTRAP_SERVERS_CONFIG,
                getBootstrapServers(),
                AdminClientConfig.DEFAULT_API_TIMEOUT_MS_CONFIG,
                5000,
                AdminClientConfig.REQUEST_TIMEOUT_MS_CONFIG,
                3000));
    }

    private static int findFreePort() {
        try (ServerSocket socket = new ServerSocket(0)) {
            return socket.getLocalPort();
        } catch (IOException e) {
            throw new IllegalStateException(e);
        }
    }
}
