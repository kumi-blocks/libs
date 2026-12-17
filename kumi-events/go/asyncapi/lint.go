package asyncapi

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/kumi-blocks/libs/kumi-events/go/catalog"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

// Lint checks a document against the rules of ADR 08: names, classes and visibility, Kafka bindings, the
// coexistence window and the size limit of public events. It returns every problem it finds.
func Lint(raw []byte) error {
	doc, err := parseDocument(raw)
	if err != nil {
		return err
	}
	var errs []error
	if doc["asyncapi"] != Version {
		errs = append(errs, fmt.Errorf("%w: asyncapi must be %s", ErrInvalidDocument, Version))
	}
	var refs []string
	if err := collectRefs(readObject(doc, "components"), &refs); err != nil {
		errs = append(errs, err)
	}
	messages := readObject(doc, "components", "messages")
	if len(messages) == 0 {
		errs = append(errs, fmt.Errorf("%w: no messages", ErrInvalidDocument))
	}
	for _, name := range slices.Sorted(maps.Keys(messages)) {
		message, _ := messages[name].(object)
		errs = append(errs, lintMessage(doc, name, message)...)
	}
	channels := readObject(doc, "channels")
	for _, name := range slices.Sorted(maps.Keys(channels)) {
		channel, _ := channels[name].(object)
		errs = append(errs, lintChannel(name, channel)...)
	}
	errs = append(errs, lintSuccessors(messages)...)
	return errors.Join(errs...)
}

func lintMessage(doc object, name string, message object) []error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%w: message %s: %s", ErrInvalidDocument, name, fmt.Sprintf(format, args...))
	}
	typeName, err := cloudevent.ParseType(name)
	if err != nil {
		return []error{fail("%v", err)}
	}
	errs := lintClassification(message, fail)
	visibility := catalog.Visibility(readString(message, extensionVisibility))
	if readString(message, extensionDataSchema) != cloudevent.BuildDataSchema(name) {
		errs = append(errs, fail("%s must be %s", extensionDataSchema, cloudevent.BuildDataSchema(name)))
	}
	if source := readString(readObject(message, "headers", "properties", cloudevent.HeaderSource), "const"); source != cloudevent.BuildSource(typeName.Product) {
		errs = append(errs, fail("header %s must be %s", cloudevent.HeaderSource, cloudevent.BuildSource(typeName.Product)))
	}
	if limit, ok := readInt(message, extensionMaxBytes); visibility == catalog.VisibilityPublic && (!ok || limit > catalog.MaxPublicEventBytes) {
		errs = append(errs, fail("public events need %s up to %d", extensionMaxBytes, catalog.MaxPublicEventBytes))
	}
	if payload := readObject(message, "payload"); payload == nil {
		errs = append(errs, fail("no payload"))
	} else if _, _, err := resolveSchema(doc, payload, nil); err != nil {
		errs = append(errs, fail("payload: %v", err))
	}
	return append(errs, lintWindow(name, message)...)
}

func lintClassification(message object, fail func(string, ...any) error) []error {
	class := catalog.Class(readString(message, extensionClass))
	visibility := catalog.Visibility(readString(message, extensionVisibility))
	switch {
	case class != catalog.ClassDomain && class != catalog.ClassControl && class != catalog.ClassCommand:
		return []error{fail("%s %q", extensionClass, class)}
	case visibility != catalog.VisibilityPublic && visibility != catalog.VisibilityInternal:
		return []error{fail("%s %q", extensionVisibility, visibility)}
	case visibility == catalog.VisibilityPublic && class != catalog.ClassDomain:
		return []error{fail("only domain facts can be public")}
	}
	return nil
}

func lintWindow(name string, message object) []error {
	deprecated := readString(message, extensionDeprecated)
	if deprecated == "" {
		return nil
	}
	start, err := time.Parse(time.DateOnly, deprecated)
	if err != nil {
		return []error{fmt.Errorf("%w: message %s: %s %q", ErrInvalidDocument, name, extensionDeprecated, deprecated)}
	}
	if want := start.Add(catalog.CoexistenceWindow).Format(time.DateOnly); readString(message, extensionSunset) != want {
		return []error{fmt.Errorf("%w: message %s: %s must be %s, %s after %s", ErrInvalidDocument, name, extensionSunset, want, catalog.CoexistenceWindow, extensionDeprecated)}
	}
	return nil
}

func lintChannel(name string, channel object) []error {
	if channel[extensionExternal] == true {
		return nil
	}
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%w: channel %s: %s", ErrInvalidDocument, name, fmt.Sprintf(format, args...))
	}
	var errs []error
	if readString(channel, "address") != name {
		errs = append(errs, fail("address must be the topic name"))
	}
	kafka := readObject(channel, "bindings", "kafka")
	if partitions, ok := readInt(kafka, "partitions"); !ok || partitions <= 0 {
		errs = append(errs, fail("kafka binding needs partitions"))
	}
	policies := readList(readObject(kafka, "topicConfiguration"), "cleanup.policy")
	if len(policies) == 0 {
		errs = append(errs, fail("kafka binding needs cleanup.policy"))
	}
	if slices.Contains(policies, any(catalog.CleanupDelete)) {
		if retention, ok := readInt(readObject(kafka, "topicConfiguration"), "retention.ms"); !ok || retention <= 0 {
			errs = append(errs, fail("delete topics need retention.ms"))
		}
	}
	for message := range readObject(channel, "messages") {
		if typeName, err := cloudevent.ParseType(message); err == nil && !strings.HasPrefix(name, typeName.Product+"."+typeName.Aggregate+".v") {
			errs = append(errs, fail("message %s is not about the aggregate of the topic", message))
		}
	}
	return errs
}

func lintSuccessors(messages object) []error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(messages)) {
		message, _ := messages[name].(object)
		if readString(message, extensionDeprecated) == "" {
			continue
		}
		old, err := cloudevent.ParseType(name)
		if err != nil {
			continue
		}
		if !hasActiveSuccessor(messages, old) {
			errs = append(errs, fmt.Errorf("%w: deprecated message %s has no newer major", ErrInvalidDocument, name))
		}
	}
	return errs
}

func hasActiveSuccessor(messages object, old cloudevent.TypeName) bool {
	for candidate, raw := range messages {
		next, err := cloudevent.ParseType(candidate)
		message, _ := raw.(object)
		if err == nil && next.Family() == old.Family() && next.Major > old.Major && readString(message, extensionDeprecated) == "" {
			return true
		}
	}
	return false
}
