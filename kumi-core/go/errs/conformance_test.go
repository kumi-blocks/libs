package errs

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"go.yaml.in/yaml/v3"
)

type baseCodesSuite struct {
	BaseCodes []struct {
		Code   string `yaml:"code"`
		Name   string `yaml:"name"`
		Status int    `yaml:"status"`
		GRPC   int    `yaml:"grpc"`
		Title  string `yaml:"title"`
	} `yaml:"base_codes"`
}

type errorsSuite struct {
	CodeFormat struct {
		Valid   []string `yaml:"valid"`
		Invalid []string `yaml:"invalid"`
	} `yaml:"code_format"`
	Problems []struct {
		Name  string `yaml:"name"`
		Error struct {
			Code    string `yaml:"code"`
			Detail  string `yaml:"detail"`
			Unknown string `yaml:"unknown"`
			Fields  []struct {
				Field string `yaml:"field"`
				Code  string `yaml:"code"`
			} `yaml:"fields"`
		} `yaml:"error"`
		Instance string         `yaml:"instance"`
		TraceID  string         `yaml:"trace_id"`
		Expected map[string]any `yaml:"expected"`
	} `yaml:"problems"`
}

func loadSuite[T any](t *testing.T, file string) T {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "conformance", file))
	if err != nil {
		t.Fatal(err)
	}
	var s T
	if err := yaml.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func loadErrorsSuite(t *testing.T) errorsSuite {
	return loadSuite[errorsSuite](t, "errors.yaml")
}

func TestConformanceBaseCodes(t *testing.T) {
	s := loadSuite[baseCodesSuite](t, "base_codes.yaml")
	for _, c := range s.BaseCodes {
		def, ok := Lookup(Code(c.Code))
		if !ok {
			t.Errorf("%s not defined", c.Code)
			continue
		}
		if def.Name != c.Name || def.Status != c.Status || def.GRPCCode != c.GRPC || def.Title != c.Title {
			t.Errorf("%s: got %+v, want name=%s status=%d grpc=%d title=%q", c.Code, def, c.Name, c.Status, c.GRPC, c.Title)
		}
	}
	kumiDefined := 0
	registryMu.RLock()
	for code := range registry {
		if len(code) > 5 && code[:5] == "KUMI-" {
			kumiDefined++
		}
	}
	registryMu.RUnlock()
	if kumiDefined != len(s.BaseCodes) {
		t.Errorf("KUMI codes defined in Go = %d, conformance = %d", kumiDefined, len(s.BaseCodes))
	}
}

func TestConformanceCodeFormat(t *testing.T) {
	s := loadErrorsSuite(t)
	for _, c := range s.CodeFormat.Valid {
		if !codePattern.MatchString(c) {
			t.Errorf("%q should be valid", c)
		}
	}
	for _, c := range s.CodeFormat.Invalid {
		if codePattern.MatchString(c) {
			t.Errorf("%q should be invalid", c)
		}
	}
}

func TestConformanceProblems(t *testing.T) {
	s := loadErrorsSuite(t)
	for _, tc := range s.Problems {
		t.Run(tc.Name, func(t *testing.T) {
			var err error
			if tc.Error.Unknown != "" {
				err = errors.New(tc.Error.Unknown)
			} else {
				def, ok := Lookup(Code(tc.Error.Code))
				if !ok {
					t.Fatalf("unknown code %s", tc.Error.Code)
				}
				e := New(def, tc.Error.Detail)
				for _, f := range tc.Error.Fields {
					e = e.WithFields(FieldError{Field: f.Field, Code: Code(f.Code)})
				}
				err = e
			}
			encoded, _ := json.Marshal(ToProblem(err, tc.Instance, tc.TraceID))
			var got map[string]any
			_ = json.Unmarshal(encoded, &got)
			wantJSON, _ := json.Marshal(tc.Expected)
			var want map[string]any
			_ = json.Unmarshal(wantJSON, &want)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("problem mismatch\n got: %s\nwant: %s", encoded, wantJSON)
			}
		})
	}
}
