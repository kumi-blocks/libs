package tenancy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"go.yaml.in/yaml/v3"
)

type Config struct {
	Source      Source `env:"TENANCY_SOURCE" envDefault:"static"`
	Mode        Mode   `env:"TENANCY_MODE" envDefault:"shared"`
	Tenants     string `env:"TENANCY_TENANTS"`
	TenantsFile string `env:"TENANCY_TENANTS_FILE"`
	TenantID    string `env:"TENANCY_TENANT_ID"`
	Schema      string `env:"TENANCY_SCHEMA"`
}

type tenantEntry struct {
	ID     string `yaml:"id"`
	Schema string `yaml:"schema"`
}

var schemaPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

func ParseMode(s string) (Mode, error) {
	switch m := Mode(s); m {
	case ModeShared, ModeSingle:
		return m, nil
	default:
		return "", fmt.Errorf("tenancy: invalid TENANCY_MODE %q, expected shared or single", s)
	}
}

func (m *Mode) UnmarshalText(b []byte) error {
	parsed, err := ParseMode(string(b))
	if err != nil {
		return err
	}
	*m = parsed
	return nil
}

func ParseSource(s string) (Source, error) {
	switch src := Source(s); src {
	case SourceStatic, SourceHashira:
		return src, nil
	default:
		return "", fmt.Errorf("tenancy: invalid TENANCY_SOURCE %q, expected static or hashira", s)
	}
}

func (s *Source) UnmarshalText(b []byte) error {
	parsed, err := ParseSource(string(b))
	if err != nil {
		return err
	}
	*s = parsed
	return nil
}

func (c Config) ValidateSource() error {
	source := c.Source
	if source == "" {
		source = SourceStatic
	}
	if _, err := ParseSource(string(source)); err != nil {
		return err
	}
	if source == SourceHashira && c.Mode == ModeSingle {
		return errors.New("tenancy: single mode resolves from static config, TENANCY_SOURCE=hashira needs shared mode")
	}
	return nil
}

func ValidateSchema(name string) error {
	if !schemaPattern.MatchString(name) {
		return fmt.Errorf("tenancy: invalid schema name %q, expected %s", name, schemaPattern)
	}
	if name == "public" || name == "information_schema" || strings.HasPrefix(name, "pg_") {
		return fmt.Errorf("tenancy: schema name %q is reserved", name)
	}
	return nil
}

func (c Config) loadEntries() ([]tenantEntry, error) {
	mode, err := ParseMode(string(c.Mode))
	if err != nil {
		return nil, err
	}
	if mode == ModeSingle {
		if c.Tenants != "" || c.TenantsFile != "" {
			return nil, errors.New("tenancy: TENANCY_TENANTS and TENANCY_TENANTS_FILE are only valid in shared mode")
		}
		return []tenantEntry{{ID: c.TenantID, Schema: c.Schema}}, nil
	}
	if c.TenantID != "" || c.Schema != "" {
		return nil, errors.New("tenancy: TENANCY_TENANT_ID and TENANCY_SCHEMA are only valid in single mode")
	}
	if c.Tenants != "" && c.TenantsFile != "" {
		return nil, errors.New("tenancy: set TENANCY_TENANTS or TENANCY_TENANTS_FILE, not both")
	}
	if c.TenantsFile != "" {
		return readTenantsFile(c.TenantsFile)
	}
	return parseTenantsList(c.Tenants)
}

func parseTenantsList(list string) ([]tenantEntry, error) {
	var entries []tenantEntry
	for item := range strings.SplitSeq(list, ",") {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		id, schema, ok := strings.Cut(item, "=")
		if !ok {
			return nil, fmt.Errorf("tenancy: invalid TENANCY_TENANTS entry %q, expected <tenant_id>=<schema>", item)
		}
		entries = append(entries, tenantEntry{ID: id, Schema: schema})
	}
	return entries, nil
}

func readTenantsFile(path string) ([]tenantEntry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("tenancy: read tenants file: %w", err)
	}
	var file struct {
		Tenants []tenantEntry `yaml:"tenants"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(&file); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("tenancy: parse tenants file %s: %w", path, err)
	}
	return file.Tenants, nil
}

func buildTenant(e tenantEntry) (Tenant, error) {
	id, err := ids.Parse(e.ID)
	if err != nil || id.IsNil() {
		return Tenant{}, fmt.Errorf("tenancy: invalid tenant id %q", e.ID)
	}
	if err := ValidateSchema(e.Schema); err != nil {
		return Tenant{}, err
	}
	return Tenant{ID: id, Resources: Resources{Schema: e.Schema}}, nil
}
