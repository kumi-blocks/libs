package pgtest

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

const (
	Image       = "postgres:18.7-alpine"
	AppRole     = "kumi_app"
	appPassword = "kumi_app_test"
)

type Database struct {
	AdminURL string
	AppURL   string
}

type Server struct {
	Database
	container *tcpostgres.PostgresContainer
}

func Start(ctx context.Context, opts ...testcontainers.ContainerCustomizer) (*Server, error) {
	container, err := tcpostgres.Run(ctx, Image, append([]testcontainers.ContainerCustomizer{tcpostgres.BasicWaitStrategies()}, opts...)...)
	server := &Server{container: container}
	if err != nil {
		server.Terminate()
		return nil, fmt.Errorf("start postgres: %w", err)
	}
	adminURL, err := container.ConnectionString(ctx, "sslmode=disable")
	if err == nil {
		server.Database, err = buildDatabase(adminURL, "")
	}
	if err == nil {
		err = server.Exec(ctx, fmt.Sprintf("CREATE ROLE %s LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD '%s'", AppRole, appPassword))
	}
	if err != nil {
		server.Terminate()
		return nil, err
	}
	return server, nil
}

func (s *Server) Terminate() {
	if err := testcontainers.TerminateContainer(s.container); err != nil {
		slog.Warn("terminate postgres", "error", err)
	}
}

func (s *Server) CreateDatabase(ctx context.Context, name string) (Database, error) {
	if err := s.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		return Database{}, err
	}
	return s.SwitchDatabase(name)
}

func (d Database) SwitchDatabase(name string) (Database, error) {
	return buildDatabase(d.AdminURL, name)
}

func (d Database) Exec(ctx context.Context, statements ...string) error {
	conn, err := pgx.Connect(ctx, d.AdminURL)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	for _, statement := range statements {
		if _, err := conn.Exec(ctx, statement); err != nil {
			return fmt.Errorf("%s: %w", statement, err)
		}
	}
	return nil
}

func (d Database) CreateTenantSchemas(ctx context.Context, schemas []string, ddl ...string) error {
	statements := make([]string, 0, (len(ddl)+5)*len(schemas))
	for _, schema := range schemas {
		name := pgx.Identifier{schema}.Sanitize()
		statements = append(statements, "CREATE SCHEMA "+name, "SET search_path TO "+name)
		statements = append(statements, ddl...)
		statements = append(statements,
			fmt.Sprintf("GRANT USAGE ON SCHEMA %s TO %s", name, AppRole),
			fmt.Sprintf("GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %s TO %s", name, AppRole),
			"RESET search_path",
		)
	}
	return d.Exec(ctx, statements...)
}

func buildDatabase(adminURL, name string) (Database, error) {
	admin, err := url.Parse(adminURL)
	if err != nil {
		return Database{}, err
	}
	if name != "" {
		admin.Path = "/" + name
	}
	app := *admin
	app.User = url.UserPassword(AppRole, appPassword)
	return Database{AdminURL: admin.String(), AppURL: app.String()}, nil
}
