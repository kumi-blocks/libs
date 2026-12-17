package asyncapi

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/kumi-blocks/libs/kumi-events/go/catalog"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
)

// Build generates the AsyncAPI 3.0 document of the catalog. The payload of each type is the component with the
// same name in the product OpenAPI, copied with the components it references, so the document has no external
// reference.
func Build(c catalog.Catalog, openapi []byte, now time.Time) ([]byte, error) {
	if err := c.Validate(now); err != nil {
		return nil, err
	}
	api, err := parseDocument(openapi)
	if err != nil {
		return nil, fmt.Errorf("asyncapi: openapi: %w", err)
	}
	schemas := object{}
	messages := object{}
	for _, t := range c.Types {
		if err := copySchema(api, t.Schema, schemas); err != nil {
			return nil, err
		}
		messages[c.BuildTypeName(t)] = buildMessage(c, t)
	}
	doc := object{
		"asyncapi":           Version,
		"info":               object{"title": c.Product + " events", "version": c.Version},
		"defaultContentType": cloudevent.DefaultContentType,
		"channels":           buildChannels(c),
		"operations":         buildOperations(c),
		"components":         object{"messages": messages, "schemas": schemas},
	}
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(doc); err != nil {
		return nil, fmt.Errorf("asyncapi: encode: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("asyncapi: encode: %w", err)
	}
	return out.Bytes(), nil
}

// Verify fails when the committed document differs from the one built from the catalog now.
func Verify(path string, built []byte) error {
	committed, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("asyncapi: read %s: %w", path, err)
	}
	if !bytes.Equal(committed, built) {
		return fmt.Errorf("asyncapi: %s is out of date with the event catalog; generate it again", path)
	}
	return nil
}

func copySchema(api object, name string, into object) error {
	if _, done := into[name]; done {
		return nil
	}
	schema := readObject(api, "components", "schemas", name)
	if schema == nil {
		return fmt.Errorf("%w: openapi has no schema %q", ErrInvalidDocument, name)
	}
	into[name] = schema
	var refs []string
	if err := collectRefs(schema, &refs); err != nil {
		return err
	}
	for _, ref := range refs {
		if err := copySchema(api, ref, into); err != nil {
			return err
		}
	}
	return nil
}

func collectRefs(node any, refs *[]string) error {
	switch v := node.(type) {
	case object:
		if ref, ok := v["$ref"].(string); ok {
			name, local := strings.CutPrefix(ref, schemaRefPrefix)
			if !local {
				return fmt.Errorf("%w: reference %q is not a local schema", ErrInvalidDocument, ref)
			}
			*refs = append(*refs, name)
		}
		for _, child := range v {
			if err := collectRefs(child, refs); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range v {
			if err := collectRefs(child, refs); err != nil {
				return err
			}
		}
	}
	return nil
}

func buildMessage(c catalog.Catalog, t catalog.EventType) object {
	name := c.BuildTypeName(t)
	message := object{
		"name":              name,
		"contentType":       cloudevent.DefaultContentType,
		"headers":           buildHeaders(c, t, name),
		"payload":           object{"$ref": schemaRefPrefix + t.Schema},
		"bindings":          object{"kafka": object{"key": object{"type": "string", "description": "<tenant id>:<aggregate id>"}, "bindingVersion": kafkaBindingVersion}},
		extensionClass:      string(t.Class),
		extensionVisibility: string(t.Visibility),
		extensionDataSchema: cloudevent.BuildDataSchema(name),
		extensionAggregate:  t.Aggregate,
	}
	if t.Summary != "" {
		message["summary"] = t.Summary
	}
	if t.Visibility == catalog.VisibilityPublic {
		message[extensionMaxBytes] = catalog.MaxPublicEventBytes
	}
	if t.IsDeprecated() {
		message[extensionDeprecated] = t.Deprecated.UTC().Format(time.DateOnly)
		message[extensionSunset] = t.SunsetAt().UTC().Format(time.DateOnly)
	}
	return message
}

func buildHeaders(c catalog.Catalog, t catalog.EventType, name string) object {
	str := func(extra object) object {
		out := object{"type": "string"}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	return object{
		"type": "object",
		"properties": object{
			cloudevent.HeaderSpecVersion:      str(object{"const": cloudevent.SpecVersion}),
			cloudevent.HeaderID:               str(object{"format": "uuid", "description": "UUIDv7; the deduplication key"}),
			cloudevent.HeaderSource:           str(object{"const": c.Source()}),
			cloudevent.HeaderType:             str(object{"const": name}),
			cloudevent.HeaderTime:             str(object{"format": "date-time"}),
			cloudevent.HeaderSubject:          str(object{"description": "id of the aggregate"}),
			cloudevent.HeaderDataSchema:       str(object{"const": cloudevent.BuildDataSchema(name)}),
			cloudevent.HeaderTenantID:         str(object{"format": "uuid"}),
			cloudevent.HeaderAggregateType:    str(object{"const": t.Aggregate}),
			cloudevent.HeaderAggregateVersion: str(object{"pattern": "^[0-9]+$"}),
			cloudevent.HeaderActorID:          str(nil),
			cloudevent.HeaderActorType:        str(object{"enum": []any{cloudevent.ActorUser, cloudevent.ActorApp, cloudevent.ActorSystem}}),
			cloudevent.HeaderContentType:      str(object{"const": cloudevent.DefaultContentType}),
			"traceparent":                     str(nil),
		},
		"required": []any{
			cloudevent.HeaderSpecVersion, cloudevent.HeaderID, cloudevent.HeaderSource, cloudevent.HeaderType,
			cloudevent.HeaderTime, cloudevent.HeaderSubject, cloudevent.HeaderDataSchema, cloudevent.HeaderTenantID,
			cloudevent.HeaderAggregateType, cloudevent.HeaderAggregateVersion, cloudevent.HeaderContentType,
		},
	}
}

func buildChannels(c catalog.Catalog) object {
	channels := object{}
	for _, topic := range c.Topics {
		messages := object{}
		for _, t := range c.Types {
			if t.Topic == topic.Name {
				name := c.BuildTypeName(t)
				messages[name] = object{"$ref": messageRefPrefix + name}
			}
		}
		config := object{"cleanup.policy": []any{topic.CleanupPolicy}}
		if topic.CleanupPolicy == catalog.CleanupDelete {
			config["retention.ms"] = topic.Retention.Milliseconds()
		}
		channels[topic.Name] = object{
			"address":  topic.Name,
			"messages": messages,
			"bindings": object{"kafka": object{
				"topic":              topic.Name,
				"partitions":         topic.Partitions,
				"topicConfiguration": config,
				"bindingVersion":     kafkaBindingVersion,
			}},
		}
	}
	for _, g := range c.Groups {
		for _, topic := range g.Topics {
			if _, own := channels[topic]; !own {
				channels[topic] = object{"address": topic, extensionExternal: true}
			}
		}
	}
	return channels
}

func buildOperations(c catalog.Catalog) object {
	operations := object{}
	for _, topic := range c.Topics {
		var messages []any
		for _, t := range c.Types {
			if t.Topic == topic.Name {
				messages = append(messages, object{"$ref": channelRefPrefix + topic.Name + "/messages/" + c.BuildTypeName(t)})
			}
		}
		operations["send."+topic.Name] = object{
			"action":   operationActionSend,
			"channel":  object{"$ref": channelRefPrefix + topic.Name},
			"messages": messages,
		}
	}
	for _, g := range c.Groups {
		for _, topic := range slices.Sorted(slices.Values(g.Topics)) {
			operations["receive."+g.Name+"."+topic] = object{
				"action":  operationActionRecvd,
				"channel": object{"$ref": channelRefPrefix + topic},
				"bindings": object{"kafka": object{
					"groupId":        object{"type": "string", "const": g.Name},
					"bindingVersion": kafkaBindingVersion,
				}},
				"x-kumi-retry-topic":       consumer.BuildRetryTopic(g.Name),
				"x-kumi-dead-letter-topic": consumer.BuildDeadLetterTopic(g.Name),
			}
		}
	}
	return operations
}
