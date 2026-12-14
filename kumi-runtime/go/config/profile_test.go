package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeProfile(t *testing.T, name, content string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name+".env"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(ConfigDirVar, dir)
	t.Setenv(ProfileVar, name)
}

func unsetForTest(t *testing.T, keys ...string) {
	t.Helper()
	for _, k := range keys {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
}

func TestApplyProfileWithoutProfileReadsNothing(t *testing.T) {
	unsetForTest(t, ProfileVar, "KUMI_PROFILE_TEST_A")
	t.Setenv(ConfigDirVar, t.TempDir())
	if err := ApplyProfile(); err != nil {
		t.Fatal(err)
	}
	if _, ok := os.LookupEnv("KUMI_PROFILE_TEST_A"); ok {
		t.Fatal("no variable expected without a profile")
	}
}

func TestApplyProfileSetsUnsetVariablesAndKeepsEnv(t *testing.T) {
	unsetForTest(t, "KUMI_PROFILE_TEST_A", "KUMI_PROFILE_TEST_C")
	t.Setenv("KUMI_PROFILE_TEST_B", "from-env")
	writeProfile(t, ProfileDev, "# comment\n\nKUMI_PROFILE_TEST_A=from-file\nKUMI_PROFILE_TEST_B=from-file\nKUMI_PROFILE_TEST_C=\"quoted value\"\n")
	if err := ApplyProfile(); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"KUMI_PROFILE_TEST_A": "from-file", "KUMI_PROFILE_TEST_B": "from-env", "KUMI_PROFILE_TEST_C": "quoted value"} {
		if got := os.Getenv(key); got != want {
			t.Fatalf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestApplyProfileExpandsReferences(t *testing.T) {
	unsetForTest(t, "KUMI_PROFILE_TEST_URL", "KUMI_PROFILE_TEST_HOSTPORT")
	t.Setenv("KUMI_DEV_HOST", "devbox")
	t.Setenv(DevUserVar, "Ana.Silva")
	writeProfile(t, ProfileLocal, "KUMI_PROFILE_TEST_HOSTPORT=${KUMI_DEV_HOST}:5432\nKUMI_PROFILE_TEST_URL=postgres://u@${KUMI_PROFILE_TEST_HOSTPORT}/kura_${KUMI_DEV_USER}\n")
	if err := ApplyProfile(); err != nil {
		t.Fatal(err)
	}
	if got, want := os.Getenv("KUMI_PROFILE_TEST_URL"), "postgres://u@devbox:5432/kura_ana_silva"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestApplyProfileFailsOnUnsetReference(t *testing.T) {
	unsetForTest(t, "KUMI_DEV_HOST", "KUMI_PROFILE_TEST_A")
	writeProfile(t, ProfileLocal, "KUMI_PROFILE_TEST_A=${KUMI_DEV_HOST}:5432\n")
	err := ApplyProfile()
	if err == nil || !strings.Contains(err.Error(), "KUMI_DEV_HOST") {
		t.Fatalf("expected an error naming KUMI_DEV_HOST, got %v", err)
	}
}

func TestApplyProfileRejectsUnknownProfile(t *testing.T) {
	t.Setenv(ProfileVar, "staging")
	if err := ApplyProfile(); err == nil {
		t.Fatal("expected error for unknown profile")
	}
}

func TestApplyProfileFailsWhenFileIsMissing(t *testing.T) {
	t.Setenv(ProfileVar, ProfileProd)
	t.Setenv(ConfigDirVar, t.TempDir())
	if err := ApplyProfile(); err == nil {
		t.Fatal("expected error for missing profile file")
	}
}

func TestApplyProfileRejectsMalformedLine(t *testing.T) {
	writeProfile(t, ProfileDev, "NOT A KEY VALUE\n")
	if err := ApplyProfile(); err == nil {
		t.Fatal("expected error for malformed line")
	}
}

func TestResolveDevUserSanitizes(t *testing.T) {
	t.Setenv(DevUserVar, "--Joao Da-Silva--")
	got, err := ResolveDevUser()
	if err != nil {
		t.Fatal(err)
	}
	if got != "joao_da_silva" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveDevUserFallsBackToOSUser(t *testing.T) {
	unsetForTest(t, DevUserVar)
	got, err := ResolveDevUser()
	if err != nil {
		t.Fatal(err)
	}
	if got == "" {
		t.Fatal("expected a name from the OS user")
	}
}

func TestLoadAppliesProfile(t *testing.T) {
	unsetForTest(t, "HTTP_ADDR")
	writeProfile(t, ProfileDev, "HTTP_ADDR=:9999\n")
	cfg, err := Load[Base]()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != ":9999" {
		t.Fatalf("got %q", cfg.HTTPAddr)
	}
}
