package postgres

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
)

const trickyPassword = `p a:ss\w'o@rd/%?&#é`

func writePasswordDir(t *testing.T, files map[string]string) {
	t.Helper()
	dir := t.TempDir()
	for user, password := range files {
		if err := os.WriteFile(filepath.Join(dir, user), []byte(password), 0o440); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PGPASSWORD", "")
	t.Setenv("PGPASSFILE", filepath.Join(dir, "no-passfile"))
	t.Setenv(PasswordDirEnv, dir)
}

func TestParseConfigReadsThePasswordOfTheUserFromTheDirectory(t *testing.T) {
	writePasswordDir(t, map[string]string{"kura_app": trickyPassword + "\n", "kura_owner": "other"})
	cfg, err := ParseConfig("postgres://kura_app@db.internal:5432/kura?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Password != trickyPassword {
		t.Fatalf("password = %q, want %q", cfg.Password, trickyPassword)
	}
}

func TestParseConfigKeepsAPasswordWrittenInTheURL(t *testing.T) {
	writePasswordDir(t, map[string]string{"kura_app": "from-file"})
	cfg, err := ParseConfig("postgres://kura_app:inline@db.internal:5432/kura")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Password != "inline" {
		t.Fatalf("password = %q, want the inline one", cfg.Password)
	}
}

func TestParseConfigWithoutTheDirectoryChangesNothing(t *testing.T) {
	t.Setenv("PGPASSWORD", "")
	t.Setenv("PGPASSFILE", filepath.Join(t.TempDir(), "none"))
	t.Setenv(PasswordDirEnv, "")
	cfg, err := ParseConfig("postgres://kura_app@db.internal:5432/kura")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Password != "" {
		t.Fatalf("password = %q, want none", cfg.Password)
	}
}

func TestParseConfigFailsWhenTheUserHasNoPasswordFile(t *testing.T) {
	writePasswordDir(t, map[string]string{"kura_app": "x"})
	for _, url := range []string{"postgres://kura_jobs@db.internal/kura", "postgres://..@db.internal/kura", "user=a/b host=db.internal"} {
		if _, err := ParseConfig(url); err == nil {
			t.Errorf("%s: expected an error", url)
		}
	}
}

func TestAppendDSNPasswordQuotesThePasswordForLibPQ(t *testing.T) {
	writePasswordDir(t, map[string]string{"kagi_engine": trickyPassword})
	dsn, err := AppendDSNPassword("user=kagi_engine host=db.internal port=5432 sslmode=disable dbname=kagi search_path=casdoor")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Password != trickyPassword || cfg.RuntimeParams["search_path"] != "casdoor" {
		t.Fatalf("parsed %q with search_path %q from %q", cfg.Password, cfg.RuntimeParams["search_path"], dsn)
	}
}

func TestAppendDSNPasswordKeepsADSNThatHasOne(t *testing.T) {
	writePasswordDir(t, map[string]string{"kagi_engine": "from-file"})
	in := "user=kagi_engine password=inline host=db.internal dbname=kagi"
	out, err := AppendDSNPassword(in)
	if err != nil || out != in {
		t.Fatalf("got %q, %v; want the DSN unchanged", out, err)
	}
}

func TestNewPoolReadsTheFileBeforeEachConnection(t *testing.T) {
	writePasswordDir(t, map[string]string{"kura_app": "first"})
	pool, err := NewPool(context.Background(), Config{URL: "postgres://kura_app@127.0.0.1:1/kura?connect_timeout=1"})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	file := filepath.Join(os.Getenv(PasswordDirEnv), "kura_app")
	if err = os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, []byte("rotated"), 0o440); err != nil {
		t.Fatal(err)
	}
	cfg := pool.Config().ConnConfig.Copy()
	if err = pool.Config().BeforeConnect(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Password != "rotated" {
		t.Fatalf("password = %q, want the rotated one", cfg.Password)
	}
}
