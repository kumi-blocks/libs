package asyncapi

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kumi-blocks/libs/kumi-events/go/catalog"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
)

const (
	GroupTopicPartitions = 3
	GroupTopicRetention  = 14 * 24 * time.Hour
)

// TopicSpec is one topic the chart creates.
type TopicSpec struct {
	Name       string            `json:"name" yaml:"name"`
	Partitions int               `json:"partitions" yaml:"partitions"`
	Config     map[string]string `json:"config" yaml:"config"`
}

// ListTopics joins the topics of several documents with the retry and dead letter topics of every consumer
// group they declare. The same topic declared differently in two documents is an error.
func ListTopics(raws ...[]byte) ([]TopicSpec, error) {
	byName := map[string]TopicSpec{}
	add := func(spec TopicSpec) error {
		if existing, ok := byName[spec.Name]; ok && !equalSpecs(existing, spec) {
			return fmt.Errorf("%w: topic %s declared differently", ErrInvalidDocument, spec.Name)
		}
		byName[spec.Name] = spec
		return nil
	}
	for _, raw := range raws {
		doc, err := parseDocument(raw)
		if err != nil {
			return nil, err
		}
		specs, err := readTopicSpecs(doc)
		if err != nil {
			return nil, err
		}
		for _, spec := range specs {
			if err := add(spec); err != nil {
				return nil, err
			}
		}
	}
	return slices.SortedFunc(maps.Values(byName), func(a, b TopicSpec) int { return strings.Compare(a.Name, b.Name) }), nil
}

func readTopicSpecs(doc object) ([]TopicSpec, error) {
	var specs []TopicSpec
	channels := readObject(doc, "channels")
	for _, name := range slices.Sorted(maps.Keys(channels)) {
		channel, _ := channels[name].(object)
		if channel[extensionExternal] == true {
			continue
		}
		kafka := readObject(channel, "bindings", "kafka")
		partitions, _ := readInt(kafka, "partitions")
		config := map[string]string{}
		topicConfig := readObject(kafka, "topicConfiguration")
		var policies []string
		for _, p := range readList(topicConfig, "cleanup.policy") {
			policies = append(policies, fmt.Sprint(p))
		}
		config["cleanup.policy"] = strings.Join(policies, ",")
		if retention, ok := readInt(topicConfig, "retention.ms"); ok {
			config["retention.ms"] = strconv.Itoa(retention)
		}
		specs = append(specs, TopicSpec{Name: name, Partitions: partitions, Config: config})
	}
	operations := readObject(doc, "operations")
	for _, name := range slices.Sorted(maps.Keys(operations)) {
		operation, _ := operations[name].(object)
		if readString(operation, "action") != operationActionRecvd {
			continue
		}
		group := readString(readObject(operation, "bindings", "kafka", "groupId"), "const")
		if group == "" {
			return nil, fmt.Errorf("%w: operation %s has no kafka groupId", ErrInvalidDocument, name)
		}
		for _, topic := range []string{consumer.BuildRetryTopic(group), consumer.BuildDeadLetterTopic(group)} {
			specs = append(specs, TopicSpec{Name: topic, Partitions: GroupTopicPartitions, Config: map[string]string{
				"cleanup.policy": catalog.CleanupDelete,
				"retention.ms":   strconv.FormatInt(GroupTopicRetention.Milliseconds(), 10),
			}})
		}
	}
	return specs, nil
}

func equalSpecs(a, b TopicSpec) bool {
	return a.Name == b.Name && a.Partitions == b.Partitions && maps.Equal(a.Config, b.Config)
}

// PublicType is one entry of the catalog Nagare serves to clients.
type PublicType struct {
	Type       string `json:"type"`
	Topic      string `json:"topic"`
	Source     string `json:"source"`
	DataSchema string `json:"dataschema"`
	Summary    string `json:"summary,omitempty"`
	Deprecated string `json:"deprecated,omitempty"`
	Sunset     string `json:"sunset,omitempty"`
	Schema     any    `json:"schema"`
}

// ListPublicTypes returns the public types of several documents, each with its payload schema made
// self-contained under $defs, for the client catalog of Nagare.
func ListPublicTypes(raws ...[]byte) ([]PublicType, error) {
	var types []PublicType
	for _, raw := range raws {
		doc, err := parseDocument(raw)
		if err != nil {
			return nil, err
		}
		messages := readObject(doc, "components", "messages")
		for _, name := range slices.Sorted(maps.Keys(messages)) {
			message, _ := messages[name].(object)
			if readString(message, extensionVisibility) != string(catalog.VisibilityPublic) {
				continue
			}
			entry, err := buildPublicType(doc, name, message)
			if err != nil {
				return nil, err
			}
			types = append(types, entry)
		}
	}
	slices.SortFunc(types, func(a, b PublicType) int { return strings.Compare(a.Type, b.Type) })
	return types, nil
}

func buildPublicType(doc object, name string, message object) (PublicType, error) {
	typeName, err := cloudevent.ParseType(name)
	if err != nil {
		return PublicType{}, err
	}
	payload := readObject(message, "payload")
	var refs []string
	if refErr := collectRefs(payload, &refs); refErr != nil {
		return PublicType{}, refErr
	}
	root := maps.Clone(payload)
	if len(refs) > 0 {
		defs := object{}
		for _, ref := range refs {
			if copyErr := copySchema(doc, ref, defs); copyErr != nil {
				return PublicType{}, copyErr
			}
		}
		root["$defs"] = defs
	}
	schema, err := rewriteRefs(root)
	if err != nil {
		return PublicType{}, err
	}
	return PublicType{
		Type:       name,
		Topic:      findTopic(doc, name),
		Source:     cloudevent.BuildSource(typeName.Product),
		DataSchema: cloudevent.BuildDataSchema(name),
		Summary:    readString(message, "summary"),
		Deprecated: readString(message, extensionDeprecated),
		Sunset:     readString(message, extensionSunset),
		Schema:     schema,
	}, nil
}

// rewriteRefs points the component references at $defs, so the schema stands alone.
func rewriteRefs(schema object) (object, error) {
	raw, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}
	raw = []byte(strings.ReplaceAll(string(raw), `"`+schemaRefPrefix, `"#/$defs/`))
	var out object
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}
