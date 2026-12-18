package azuritetest

import (
	"context"
	"fmt"
	"log/slog"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/service"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	Image = "mcr.microsoft.com/azure-storage/azurite:3.38.0"
	// AccountName and AccountKey are Azurite's well-known development account.
	AccountName = "devstoreaccount1"
	AccountKey  = "Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw=="
	port        = "10000/tcp"
)

type Server struct {
	// AccountURL is http://host:port/devstoreaccount1.
	AccountURL string
	container  testcontainers.Container
}

func Start(ctx context.Context, opts ...testcontainers.ContainerCustomizer) (*Server, error) {
	req := testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        Image,
			ExposedPorts: []string{port},
			Cmd:          []string{"azurite-blob", "--blobHost", "0.0.0.0", "--loose", "--skipApiVersionCheck"},
			WaitingFor:   wait.ForListeningPort(port),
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
		return nil, fmt.Errorf("start azurite: %w", err)
	}
	endpoint, err := container.PortEndpoint(ctx, port, "http")
	if err != nil {
		server.Terminate()
		return nil, err
	}
	server.AccountURL = endpoint + "/" + AccountName
	return server, nil
}

func (s *Server) Terminate() {
	if err := testcontainers.TerminateContainer(s.container); err != nil {
		slog.Warn("terminate azurite", "error", err)
	}
}

func (s *Server) CreateContainer(ctx context.Context, name string) error {
	key, err := service.NewSharedKeyCredential(AccountName, AccountKey)
	if err != nil {
		return err
	}
	client, err := service.NewClientWithSharedKeyCredential(s.AccountURL+"/", key, nil)
	if err != nil {
		return err
	}
	if _, err = client.CreateContainer(ctx, name, nil); err != nil {
		return fmt.Errorf("create container %s: %w", name, err)
	}
	return nil
}

// Configure points STORAGE_* at the emulator for the rest of the test.
func (s *Server) Configure(t testing.TB) {
	t.Helper()
	t.Setenv("STORAGE_PROVIDER", "azure")
	t.Setenv("STORAGE_AZURE_ACCOUNT_URL", s.AccountURL)
	t.Setenv("STORAGE_AZURE_ACCOUNT_KEY", AccountKey)
	t.Setenv("STORAGE_REQUIRE_ENCRYPTION", "true")
}
