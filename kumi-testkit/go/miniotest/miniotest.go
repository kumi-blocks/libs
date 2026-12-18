package miniotest

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	// Image is the last MinIO server build still published without a registry login; it ships the mc client.
	Image     = "bitnamilegacy/minio:2025.7.23"
	AccessKey = "kumi-test"
	SecretKey = "kumi-test-secret"
	Region    = "us-east-1"
	port      = "9000/tcp"
	// kmsKeyName names the static key that lets MinIO encrypt at rest (SSE-S3) without a KMS.
	kmsKeyName = "kumi-test-key"
)

type Server struct {
	// Endpoint is host:port, plain HTTP.
	Endpoint  string
	container testcontainers.Container
}

// Start runs MinIO with a static encryption key, so buckets can have SSE-S3 by default as they do in production.
func Start(ctx context.Context, opts ...testcontainers.ContainerCustomizer) (*Server, error) {
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	req := testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        Image,
			ExposedPorts: []string{port},
			Env: map[string]string{
				"MINIO_ROOT_USER": AccessKey, "MINIO_ROOT_PASSWORD": SecretKey, "MINIO_KMS_SECRET_KEY": kmsKeyName + ":" + key,
			},
			WaitingFor: wait.ForHTTP("/minio/health/live").WithPort(port),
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
		return nil, fmt.Errorf("start minio: %w", err)
	}
	if server.Endpoint, err = container.PortEndpoint(ctx, port, ""); err != nil {
		server.Terminate()
		return nil, err
	}
	return server, nil
}

func (s *Server) Terminate() {
	if err := testcontainers.TerminateContainer(s.container); err != nil {
		slog.Warn("terminate minio", "error", err)
	}
}

// CreateBucket makes a bucket with SSE-S3 by default; lock turns object lock on, which only a new bucket can get.
func (s *Server) CreateBucket(ctx context.Context, name string, lock bool) error {
	mb := []string{"mc", "mb"}
	if lock {
		mb = append(mb, "--with-lock")
	}
	if err := s.runClient(ctx, append(mb, "local/"+name)...); err != nil {
		return err
	}
	return s.runClient(ctx, "mc", "encrypt", "set", "sse-s3", "local/"+name)
}

// Configure points STORAGE_* at the server for the rest of the test.
func (s *Server) Configure(t testing.TB) {
	t.Helper()
	for name, value := range map[string]string{
		"STORAGE_PROVIDER": "s3", "STORAGE_S3_ENDPOINT": s.Endpoint, "STORAGE_S3_REGION": Region,
		"STORAGE_S3_SECURE": "false", "STORAGE_S3_PATH_STYLE": "true",
		"STORAGE_S3_ACCESS_KEY": AccessKey, "STORAGE_S3_SECRET_KEY": SecretKey, "STORAGE_REQUIRE_ENCRYPTION": "true",
	} {
		t.Setenv(name, value)
	}
}

func (s *Server) runClient(ctx context.Context, cmd ...string) error {
	env := []string{"MC_HOST_local=http://" + AccessKey + ":" + SecretKey + "@127.0.0.1:9000", "MC_CONFIG_DIR=/tmp/.mc"}
	code, out, err := s.container.Exec(ctx, cmd, tcexec.Multiplexed(), tcexec.WithEnv(env))
	if err != nil {
		return fmt.Errorf("%s: %w", strings.Join(cmd, " "), err)
	}
	if code != 0 {
		raw, _ := io.ReadAll(out)
		return fmt.Errorf("%s: exit %d: %s", strings.Join(cmd, " "), code, strings.TrimSpace(string(raw)))
	}
	return nil
}
