package catalog

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

type Class string

const (
	ClassDomain  Class = "domain"
	ClassControl Class = "control"
	ClassCommand Class = "command"
	// ClassAudit is a fact recorded only for the customer audit trail (ADR 23); it is never public.
	ClassAudit Class = "audit"
)

// IsKnown reports whether the class is one of the classes of ADR 08 and ADR 23.
func (c Class) IsKnown() bool {
	switch c {
	case ClassDomain, ClassControl, ClassCommand, ClassAudit:
		return true
	}
	return false
}

type Visibility string

const (
	VisibilityPublic   Visibility = "public"
	VisibilityInternal Visibility = "internal"
)

const (
	CleanupDelete  = "delete"
	CleanupCompact = "compact"

	// CoexistenceWindow is how long a deprecated major keeps being published next to its successor (ADR 08, E3).
	CoexistenceWindow = 180 * 24 * time.Hour
	// MaxPublicEventBytes is the largest event that goes to clients (ADR 08).
	MaxPublicEventBytes = 256 * 1024
)

var (
	ErrInvalidCatalog = errors.New("catalog: invalid catalog")

	productPattern = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
	topicPattern   = regexp.MustCompile(`^([a-z][a-z0-9]*)\.([a-z][a-z0-9_]*)\.v[1-9][0-9]*$`)
	groupPattern   = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

type Topic struct {
	Name          string
	Partitions    int
	CleanupPolicy string
	// Retention applies to delete topics; compacted topics keep the last value of each key forever.
	Retention time.Duration
}

type EventType struct {
	Aggregate  string
	Fact       string
	Major      int
	Topic      string
	Class      Class
	Visibility Visibility
	// Schema is the name of the component of the product OpenAPI that describes the payload.
	Schema  string
	Summary string
	// Deprecated is when the successor major started being published; the zero value means active.
	Deprecated time.Time
}

func (t EventType) IsDeprecated() bool {
	return !t.Deprecated.IsZero()
}

func (t EventType) SunsetAt() time.Time {
	if !t.IsDeprecated() {
		return time.Time{}
	}
	return t.Deprecated.Add(CoexistenceWindow)
}

func (t EventType) isPublishedAt(now time.Time) bool {
	return !t.IsDeprecated() || now.Before(t.SunsetAt())
}

// Group is a consumer group of the product; each one also reads <Name>.retry and writes <Name>.dlq.
type Group struct {
	Name   string
	Topics []string
}

// Catalog is the source of the events of a product: the AsyncAPI, the topic list and the client catalog
// are generated from it.
type Catalog struct {
	Product string
	Version string
	Topics  []Topic
	Types   []EventType
	Groups  []Group
}

func (c Catalog) Source() string {
	return cloudevent.BuildSource(c.Product)
}

func (c Catalog) BuildTypeName(t EventType) string {
	return cloudevent.TypeName{Product: c.Product, Aggregate: t.Aggregate, Fact: t.Fact, Major: t.Major}.String()
}

func (c Catalog) FindType(name string) (EventType, bool) {
	for _, t := range c.Types {
		if c.BuildTypeName(t) == name {
			return t, true
		}
	}
	return EventType{}, false
}

func (c Catalog) FindTopic(name string) (Topic, bool) {
	for _, t := range c.Topics {
		if t.Name == name {
			return t, true
		}
	}
	return Topic{}, false
}

// Validate checks the naming rules of ADR 08 and the coexistence window: a deprecated major needs a successor
// on the same topic, and it must be removed from the catalog once its window has ended.
func (c Catalog) Validate(now time.Time) error {
	if !productPattern.MatchString(c.Product) {
		return fmt.Errorf("%w: product %q", ErrInvalidCatalog, c.Product)
	}
	if c.Version == "" {
		return fmt.Errorf("%w: version is required", ErrInvalidCatalog)
	}
	var errs []error
	errs = append(errs, c.validateTopics()...)
	seen := map[string]bool{}
	for _, t := range c.Types {
		name := c.BuildTypeName(t)
		if seen[name] {
			errs = append(errs, fmt.Errorf("%w: type %s declared twice", ErrInvalidCatalog, name))
		}
		seen[name] = true
		errs = append(errs, c.validateType(t, name, now)...)
	}
	errs = append(errs, c.validateGroups()...)
	return errors.Join(errs...)
}

func (c Catalog) validateTopics() []error {
	var errs []error
	seen := map[string]bool{}
	for _, t := range c.Topics {
		parts := topicPattern.FindStringSubmatch(t.Name)
		switch {
		case parts == nil || parts[1] != c.Product:
			errs = append(errs, fmt.Errorf("%w: topic %q is not %s.<aggregate>.v<N>", ErrInvalidCatalog, t.Name, c.Product))
		case seen[t.Name]:
			errs = append(errs, fmt.Errorf("%w: topic %s declared twice", ErrInvalidCatalog, t.Name))
		case t.Partitions <= 0:
			errs = append(errs, fmt.Errorf("%w: topic %s needs partitions", ErrInvalidCatalog, t.Name))
		case t.CleanupPolicy != CleanupDelete && t.CleanupPolicy != CleanupCompact:
			errs = append(errs, fmt.Errorf("%w: topic %s cleanup policy %q", ErrInvalidCatalog, t.Name, t.CleanupPolicy))
		case t.CleanupPolicy == CleanupDelete && t.Retention <= 0:
			errs = append(errs, fmt.Errorf("%w: delete topic %s needs a retention", ErrInvalidCatalog, t.Name))
		}
		seen[t.Name] = true
	}
	return errs
}

func (c Catalog) validateType(t EventType, name string, now time.Time) []error {
	var errs []error
	if _, err := cloudevent.ParseType(name); err != nil {
		errs = append(errs, fmt.Errorf("%w: %w", ErrInvalidCatalog, err))
	}
	topic, ok := c.FindTopic(t.Topic)
	if !ok {
		errs = append(errs, fmt.Errorf("%w: type %s uses undeclared topic %q", ErrInvalidCatalog, name, t.Topic))
	} else if parts := topicPattern.FindStringSubmatch(topic.Name); parts != nil && parts[2] != t.Aggregate {
		errs = append(errs, fmt.Errorf("%w: type %s is not about the aggregate of topic %s", ErrInvalidCatalog, name, topic.Name))
	}
	if err := validateClassification(t, name); err != nil {
		errs = append(errs, err)
	}
	if t.Schema == "" {
		errs = append(errs, fmt.Errorf("%w: type %s needs a payload schema", ErrInvalidCatalog, name))
	}
	return append(errs, c.validateWindow(t, name, now)...)
}

func validateClassification(t EventType, name string) error {
	switch {
	case !t.Class.IsKnown():
		return fmt.Errorf("%w: type %s class %q", ErrInvalidCatalog, name, t.Class)
	case t.Visibility != VisibilityPublic && t.Visibility != VisibilityInternal:
		return fmt.Errorf("%w: type %s visibility %q", ErrInvalidCatalog, name, t.Visibility)
	case t.Class != ClassDomain && t.Visibility == VisibilityPublic:
		return fmt.Errorf("%w: type %s: only domain facts can be public", ErrInvalidCatalog, name)
	}
	return nil
}

func (c Catalog) validateWindow(t EventType, name string, now time.Time) []error {
	if !t.IsDeprecated() {
		return nil
	}
	var errs []error
	if !t.isPublishedAt(now) {
		errs = append(errs, fmt.Errorf("%w: type %s ended its coexistence window on %s; remove it", ErrInvalidCatalog, name, t.SunsetAt().Format(time.DateOnly)))
	}
	if !c.hasSuccessor(t) {
		errs = append(errs, fmt.Errorf("%w: deprecated type %s has no newer major on topic %s", ErrInvalidCatalog, name, t.Topic))
	}
	return errs
}

func (c Catalog) hasSuccessor(t EventType) bool {
	for _, other := range c.Types {
		if other.Aggregate == t.Aggregate && other.Fact == t.Fact && other.Major > t.Major && other.Topic == t.Topic && !other.IsDeprecated() {
			return true
		}
	}
	return false
}

func (c Catalog) validateGroups() []error {
	var errs []error
	for _, g := range c.Groups {
		if !groupPattern.MatchString(g.Name) || len(g.Topics) == 0 {
			errs = append(errs, fmt.Errorf("%w: group %q needs a name and topics", ErrInvalidCatalog, g.Name))
		}
		for _, topic := range g.Topics {
			if !topicPattern.MatchString(topic) {
				errs = append(errs, fmt.Errorf("%w: group %s reads invalid topic %q", ErrInvalidCatalog, g.Name, topic))
			}
		}
	}
	return errs
}

func formatMajor(major int) string {
	return "v" + strconv.Itoa(major)
}
