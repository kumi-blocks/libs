package ids

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"go.yaml.in/yaml/v3"
)

type uuidSuite struct {
	Generate []struct {
		Name      string `yaml:"name"`
		UnixMs    int64  `yaml:"unix_ms"`
		RandomHex string `yaml:"random_hex"`
		Expected  string `yaml:"expected"`
	} `yaml:"generate"`
	Parse struct {
		Valid   []string `yaml:"valid"`
		Invalid []string `yaml:"invalid"`
	} `yaml:"parse"`
}

func TestConformanceUUIDv7(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "conformance", "uuidv7.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var s uuidSuite
	if err := yaml.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	for _, tc := range s.Generate {
		random, _ := hex.DecodeString(tc.RandomHex)
		g := NewGeneratorWithRandom(clock.NewFake(time.UnixMilli(tc.UnixMs)), bytes.NewReader(random))
		if got := g.MustNewV7().String(); got != tc.Expected {
			t.Errorf("%s: got %s, want %s", tc.Name, got, tc.Expected)
		}
	}
	for _, v := range s.Parse.Valid {
		if _, err := ParseV7(v); err != nil {
			t.Errorf("%q should parse: %v", v, err)
		}
	}
	for _, v := range s.Parse.Invalid {
		if _, err := ParseV7(v); err == nil {
			t.Errorf("%q should be rejected", v)
		}
	}
}
