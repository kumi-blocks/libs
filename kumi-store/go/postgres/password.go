package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
)

// PasswordDirEnv names the directory that holds one file per database user, named after the user and holding its
// password. A connection string without a password takes it from there, so no password sits in a URL.
const PasswordDirEnv = "KUMI_DB_PASSWORD_DIR"

// ParseConfig is pgx.ParseConfig plus the password of the user from PasswordDirEnv when the connection string has none.
func ParseConfig(connString string) (*pgx.ConnConfig, error) {
	cfg, err := pgx.ParseConfig(connString)
	if err != nil {
		return nil, err
	}
	if !needsPasswordFile(cfg) {
		return cfg, nil
	}
	if cfg.Password, err = readPassword(cfg.User); err != nil {
		return nil, err
	}
	return cfg, nil
}

// AppendDSNPassword adds password='...' to a key=value connection string (the lib/pq syntax) when it has none and
// PasswordDirEnv is set.
func AppendDSNPassword(dsn string) (string, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return "", err
	}
	if !needsPasswordFile(cfg) {
		return dsn, nil
	}
	password, err := readPassword(cfg.User)
	if err != nil {
		return "", err
	}
	quoted := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(password)
	return strings.TrimSpace(dsn) + " password='" + quoted + "'", nil
}

func needsPasswordFile(cfg *pgx.ConnConfig) bool {
	return cfg.Password == "" && os.Getenv(PasswordDirEnv) != ""
}

// refreshPassword reads the file again before each new connection of a pool, so a rotated Secret needs no restart.
func refreshPassword(_ context.Context, cfg *pgx.ConnConfig) error {
	password, err := readPassword(cfg.User)
	if err != nil {
		return err
	}
	cfg.Password = password
	return nil
}

func readPassword(user string) (string, error) {
	if user == "" || user == "." || user == ".." || strings.ContainsAny(user, `/\`) {
		return "", fmt.Errorf("postgres: user %q cannot name a password file", user)
	}
	raw, err := os.ReadFile(filepath.Join(os.Getenv(PasswordDirEnv), user))
	if err != nil {
		return "", fmt.Errorf("postgres: password of %s: %w", user, err)
	}
	password := strings.TrimSuffix(string(raw), "\n")
	if password == "" {
		return "", errors.New("postgres: the password file of " + user + " is empty")
	}
	return password, nil
}
