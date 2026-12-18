package gcstest

import (
	"context"
	"fmt"
	"log/slog"
	"testing"

	gstorage "cloud.google.com/go/storage"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"google.golang.org/api/option"
)

const (
	Image   = "fsouza/fake-gcs-server:1.56.1"
	Project = "kumi-test"
	port    = "4443/tcp"
)

type Server struct {
	// Endpoint is the JSON API root, http://host:port/storage/v1/.
	Endpoint  string
	container testcontainers.Container
}

func Start(ctx context.Context, opts ...testcontainers.ContainerCustomizer) (*Server, error) {
	req := testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        Image,
			ExposedPorts: []string{port},
			Cmd:          []string{"-scheme", "http", "-backend", "memory", "-port", "4443"},
			WaitingFor:   wait.ForHTTP("/storage/v1/b?project=" + Project).WithPort(port),
		},
		Started: true,
	}
	for _, opt := range opts {
		if err := opt.Customize(&req); err != nil {
			return nil, err
		}
	}
	container, err := testcontainers.GenericContainer(ctx, req)
	server := &Server{container: container}
	if err != nil {
		server.Terminate()
		return nil, fmt.Errorf("start fake-gcs-server: %w", err)
	}
	endpoint, err := container.PortEndpoint(ctx, port, "http")
	if err != nil {
		server.Terminate()
		return nil, err
	}
	server.Endpoint = endpoint + "/storage/v1/"
	return server, nil
}

func (s *Server) Terminate() {
	if err := testcontainers.TerminateContainer(s.container); err != nil {
		slog.Warn("terminate fake-gcs-server", "error", err)
	}
}

func (s *Server) CreateBucket(ctx context.Context, name string) error {
	client, err := gstorage.NewClient(ctx, option.WithEndpoint(s.Endpoint), option.WithoutAuthentication())
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()
	if err = client.Bucket(name).Create(ctx, Project, nil); err != nil {
		return fmt.Errorf("create bucket %s: %w", name, err)
	}
	return nil
}

// Configure points STORAGE_* at the emulator for the rest of the test.
func (s *Server) Configure(t testing.TB) {
	t.Helper()
	t.Setenv("STORAGE_PROVIDER", "gcs")
	t.Setenv("STORAGE_GCS_PROJECT", Project)
	t.Setenv("STORAGE_GCS_ENDPOINT", s.Endpoint)
	t.Setenv("STORAGE_REQUIRE_ENCRYPTION", "true")
}
