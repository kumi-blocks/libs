package asyncapi

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Change is a difference between two documents that breaks consumers of the same major version.
type Change struct {
	Message string
	Path    string
	Reason  string
}

func (c Change) String() string {
	if c.Path == "" {
		return c.Message + ": " + c.Reason
	}
	return c.Message + " " + c.Path + ": " + c.Reason
}

// Diff lists the breaking changes from base to head within each event type. A change that breaks needs a new
// major version instead; removing a type is allowed only after its coexistence window.
func Diff(base, head []byte, now time.Time) ([]Change, error) {
	baseDoc, err := parseDocument(base)
	if err != nil {
		return nil, fmt.Errorf("asyncapi: base: %w", err)
	}
	headDoc, err := parseDocument(head)
	if err != nil {
		return nil, fmt.Errorf("asyncapi: head: %w", err)
	}
	baseMessages := readObject(baseDoc, "components", "messages")
	headMessages := readObject(headDoc, "components", "messages")
	var changes []Change
	for _, name := range slices.Sorted(maps.Keys(baseMessages)) {
		old, _ := baseMessages[name].(object)
		current, ok := headMessages[name].(object)
		if !ok {
			if sunset, err := time.Parse(time.DateOnly, readString(old, extensionSunset)); err != nil || now.Before(sunset) {
				changes = append(changes, Change{Message: name, Reason: "type removed before the end of its coexistence window"})
			}
			continue
		}
		if oldTopic, newTopic := findTopic(baseDoc, name), findTopic(headDoc, name); oldTopic != newTopic {
			changes = append(changes, Change{Message: name, Reason: fmt.Sprintf("topic changed from %s to %s", oldTopic, newTopic)})
		}
		cmp := schemaComparison{message: name, base: baseDoc, head: headDoc}
		cmp.compare("payload", readObject(old, "payload"), readObject(current, "payload"), map[string]bool{})
		changes = append(changes, cmp.changes...)
	}
	return changes, nil
}

func findTopic(doc object, message string) string {
	channels := readObject(doc, "channels")
	for _, name := range slices.Sorted(maps.Keys(channels)) {
		channel, _ := channels[name].(object)
		if _, ok := readObject(channel, "messages")[message]; ok {
			return name
		}
	}
	return ""
}

type schemaComparison struct {
	message string
	base    object
	head    object
	changes []Change
}

func (c *schemaComparison) report(path, format string, args ...any) {
	c.changes = append(c.changes, Change{Message: c.message, Path: path, Reason: fmt.Sprintf(format, args...)})
}

func (c *schemaComparison) compare(path string, old, current object, seen map[string]bool) {
	old, oldRef, err := resolveSchema(c.base, old, seen)
	if err != nil {
		c.report(path, "base: %v", err)
		return
	}
	current, _, err = resolveSchema(c.head, current, seen)
	if err != nil {
		c.report(path, "head: %v", err)
		return
	}
	if old == nil || current == nil {
		return
	}
	if oldRef != "" {
		seen = maps.Clone(seen)
		seen[oldRef] = true
	}
	if oldTypes, newTypes := readTypes(old), readTypes(current); !slices.Equal(oldTypes, newTypes) {
		c.report(path, "type changed from %v to %v", oldTypes, newTypes)
		return
	}
	if readString(old, "format") != readString(current, "format") {
		c.report(path, "format changed from %q to %q", readString(old, "format"), readString(current, "format"))
	}
	c.compareEnum(path, old, current)
	c.compareProperties(path, old, current, seen)
	if oldItems, newItems := readObject(old, "items"), readObject(current, "items"); oldItems != nil && newItems != nil {
		c.compare(path+"[]", oldItems, newItems, seen)
	}
}

func (c *schemaComparison) compareEnum(path string, old, current object) {
	oldValues, newValues := readList(old, "enum"), readList(current, "enum")
	if len(oldValues) == 0 && len(newValues) == 0 {
		return
	}
	if len(newValues) > 0 && len(oldValues) == 0 {
		c.report(path, "enum added to an open value")
		return
	}
	for _, value := range oldValues {
		if len(newValues) > 0 && !slices.Contains(newValues, value) {
			c.report(path, "enum value %v removed", value)
		}
	}
	open, _ := current[extensionOpenEnum].(bool)
	for _, value := range newValues {
		if !open && !slices.Contains(oldValues, value) {
			c.report(path, "enum value %v added to a closed enum (mark it %s: true to allow)", value, extensionOpenEnum)
		}
	}
}

func (c *schemaComparison) compareProperties(path string, old, current object, seen map[string]bool) {
	oldProps, newProps := readObject(old, "properties"), readObject(current, "properties")
	oldRequired, newRequired := readStrings(old, "required"), readStrings(current, "required")
	for _, field := range newRequired {
		if !slices.Contains(oldRequired, field) {
			c.report(path+"."+field, "field became required")
		}
	}
	for _, field := range oldRequired {
		if !slices.Contains(newRequired, field) {
			c.report(path+"."+field, "required field removed or made optional")
		}
	}
	for _, field := range slices.Sorted(maps.Keys(oldProps)) {
		oldField, _ := oldProps[field].(object)
		newField, ok := newProps[field].(object)
		if ok {
			c.compare(path+"."+field, oldField, newField, seen)
		}
	}
}

func readTypes(schema object) []string {
	var types []string
	switch v := schema["type"].(type) {
	case string:
		types = []string{v}
	case []any:
		for _, t := range v {
			if s, ok := t.(string); ok {
				types = append(types, s)
			}
		}
	}
	if schema["nullable"] == true && !slices.Contains(types, "null") {
		types = append(types, "null")
	}
	slices.Sort(types)
	return types
}

func readStrings(o object, key string) []string {
	var values []string
	for _, v := range readList(o, key) {
		if s, ok := v.(string); ok {
			values = append(values, s)
		}
	}
	return values
}

func FormatChanges(changes []Change) string {
	lines := make([]string, len(changes))
	for i, change := range changes {
		lines[i] = change.String()
	}
	return strings.Join(lines, "\n")
}
