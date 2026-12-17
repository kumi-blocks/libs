package apidocs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"
)

type specDocument struct {
	json []byte
	yaml []byte
}

// parseSpec reads an OpenAPI 3 document in JSON or YAML and returns it in both formats. The input is served as is
// in its own format; servers, when given, replace the servers of the document in both.
func parseSpec(spec []byte, servers []string) (specDocument, error) {
	trimmed := bytes.TrimSpace(spec)
	if len(trimmed) == 0 {
		return specDocument{}, errors.New("apidocs: the OpenAPI document is empty")
	}
	var raw any
	if err := yaml.Unmarshal(trimmed, &raw); err != nil {
		return specDocument{}, fmt.Errorf("apidocs: read the OpenAPI document: %w", err)
	}
	doc, ok := normalizeValue(raw).(map[string]any)
	if !ok {
		return specDocument{}, errors.New("apidocs: the OpenAPI document must be an object")
	}
	version, _ := doc["openapi"].(string)
	if !strings.HasPrefix(version, "3.") {
		return specDocument{}, fmt.Errorf("apidocs: openapi is %q, want a 3.x document", version)
	}
	isJSON := trimmed[0] == '{'
	if len(servers) > 0 {
		doc["servers"] = buildServers(servers)
	}
	out := specDocument{}
	var err error
	if isJSON && len(servers) == 0 {
		out.json = trimmed
	} else if out.json, err = json.MarshalIndent(doc, "", "  "); err != nil {
		return specDocument{}, fmt.Errorf("apidocs: write the OpenAPI document as JSON: %w", err)
	}
	if !isJSON && len(servers) == 0 {
		out.yaml = trimmed
	} else if out.yaml, err = yaml.Marshal(doc); err != nil {
		return specDocument{}, fmt.Errorf("apidocs: write the OpenAPI document as YAML: %w", err)
	}
	return out, nil
}

func buildServers(urls []string) []any {
	servers := make([]any, 0, len(urls))
	for _, url := range urls {
		servers = append(servers, map[string]any{"url": url})
	}
	return servers
}

// normalizeValue turns the maps YAML decodes with non-string keys, such as unquoted response codes, into
// map[string]any, so the document can be written as JSON.
func normalizeValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, item := range t {
			t[k] = normalizeValue(item)
		}
		return t
	case map[any]any:
		m := make(map[string]any, len(t))
		for k, item := range t {
			m[fmt.Sprint(k)] = normalizeValue(item)
		}
		return m
	case []any:
		for i, item := range t {
			t[i] = normalizeValue(item)
		}
		return t
	default:
		return v
	}
}
