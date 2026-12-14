package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	ProfileVar   = "KUMI_ENV"
	ConfigDirVar = "KUMI_CONFIG_DIR"
	DevUserVar   = "KUMI_DEV_USER"

	ProfileLocal = "local"
	ProfileDev   = "dev"
	ProfileProd  = "prod"

	defaultConfigDir = "config"
)

var (
	profiles      = []string{ProfileLocal, ProfileDev, ProfileProd}
	keyPattern    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	invalidInUser = regexp.MustCompile(`[^a-z0-9_]+`)
)

// ApplyProfile reads <KUMI_CONFIG_DIR>/<KUMI_ENV>.env and sets every variable it holds that the
// process environment does not set yet, so real environment variables always win over the file.
// Values may reference variables with ${NAME}; a reference to an unset variable is an error.
// Without KUMI_ENV nothing is read.
func ApplyProfile() error {
	profile := os.Getenv(ProfileVar)
	if profile == "" {
		return nil
	}
	if !slices.Contains(profiles, profile) {
		return fmt.Errorf("config: invalid %s %q, expected one of %s", ProfileVar, profile, strings.Join(profiles, ", "))
	}
	if profile == ProfileLocal {
		if err := setDefaultDevUser(); err != nil {
			return err
		}
	}
	dir := os.Getenv(ConfigDirVar)
	if dir == "" {
		dir = defaultConfigDir
	}
	path := filepath.Join(dir, profile+".env")
	entries, err := readEnvFile(path)
	if err != nil {
		return fmt.Errorf("config: profile %s: %w", profile, err)
	}
	for _, e := range entries {
		if _, set := os.LookupEnv(e.key); set {
			continue
		}
		value, err := expandValue(e.value)
		if err != nil {
			return fmt.Errorf("config: %s:%d %s: %w", path, e.line, e.key, err)
		}
		if err := os.Setenv(e.key, value); err != nil {
			return fmt.Errorf("config: set %s: %w", e.key, err)
		}
	}
	return nil
}

// ResolveDevUser returns the name that isolates a developer's local run: KUMI_DEV_USER, else the
// OS user, lowercased and reduced to [a-z0-9_] so it fits a database or consumer group name.
func ResolveDevUser() (string, error) {
	name := os.Getenv(DevUserVar)
	if name == "" {
		current, err := user.Current()
		if err != nil {
			return "", fmt.Errorf("config: resolve %s: %w", DevUserVar, err)
		}
		name = current.Username
	}
	name = strings.Trim(invalidInUser.ReplaceAllString(strings.ToLower(name), "_"), "_")
	if name == "" {
		return "", fmt.Errorf("config: %s resolves to an empty name, set it explicitly", DevUserVar)
	}
	return name, nil
}

func setDefaultDevUser() error {
	name, err := ResolveDevUser()
	if err != nil {
		return err
	}
	return os.Setenv(DevUserVar, name)
}

type envEntry struct {
	key   string
	value string
	line  int
}

func readEnvFile(path string) ([]envEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var entries []envEntry
	scanner := bufio.NewScanner(f)
	for n := 1; scanner.Scan(); n++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || !keyPattern.MatchString(key) {
			return nil, fmt.Errorf("%s:%d: expected KEY=value", path, n)
		}
		entries = append(entries, envEntry{key: key, value: unquote(strings.TrimSpace(value)), line: n})
	}
	return entries, scanner.Err()
}

func unquote(v string) string {
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		return v[1 : len(v)-1]
	}
	return v
}

func expandValue(v string) (string, error) {
	var missing []string
	out := os.Expand(v, func(name string) string {
		value, ok := os.LookupEnv(name)
		if !ok || value == "" {
			missing = append(missing, name)
		}
		return value
	})
	if len(missing) > 0 {
		return "", errors.New("unset variable " + strings.Join(missing, ", "))
	}
	return out, nil
}
