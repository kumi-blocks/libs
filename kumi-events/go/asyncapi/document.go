package asyncapi

import (
	"errors"
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	Version              = "3.0.0"
	kafkaBindingVersion  = "0.5.0"
	schemaRefPrefix      = "#/components/schemas/"
	messageRefPrefix     = "#/components/messages/"
	channelRefPrefix     = "#/channels/"
	extensionClass       = "x-kumi-class"
	extensionVisibility  = "x-kumi-visibility"
	extensionDataSchema  = "x-kumi-dataschema"
	extensionDeprecated  = "x-kumi-deprecated"
	extensionSunset      = "x-kumi-sunset"
	extensionMaxBytes    = "x-kumi-max-bytes"
	extensionOpenEnum    = "x-kumi-open-enum"
	extensionExternal    = "x-kumi-external"
	extensionAggregate   = "x-kumi-aggregate"
	operationActionSend  = "send"
	operationActionRecvd = "receive"
)

var ErrInvalidDocument = errors.New("asyncapi: invalid document")

type object = map[string]any

func parseDocument(raw []byte) (object, error) {
	var doc object
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDocument, err)
	}
	if doc == nil {
		return nil, fmt.Errorf("%w: empty document", ErrInvalidDocument)
	}
	return doc, nil
}

func readObject(o object, path ...string) object {
	current := o
	for _, key := range path {
		next, ok := current[key].(object)
		if !ok {
			return nil
		}
		current = next
	}
	return current
}

func readString(o object, key string) string {
	value, _ := o[key].(string)
	return value
}

func readList(o object, key string) []any {
	value, _ := o[key].([]any)
	return value
}

func readInt(o object, key string) (int, bool) {
	switch v := o[key].(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), v == float64(int(v))
	}
	return 0, false
}

// resolveSchema follows local schema references; seen guards against recursive schemas.
func resolveSchema(doc object, schema object, seen map[string]bool) (object, string, error) {
	ref := readString(schema, "$ref")
	if ref == "" {
		return schema, "", nil
	}
	name, ok := strings.CutPrefix(ref, schemaRefPrefix)
	if !ok {
		return nil, "", fmt.Errorf("%w: reference %q is not local", ErrInvalidDocument, ref)
	}
	if seen[name] {
		return nil, name, nil
	}
	target := readObject(doc, "components", "schemas", name)
	if target == nil {
		return nil, "", fmt.Errorf("%w: schema %q not found", ErrInvalidDocument, name)
	}
	return target, name, nil
}
