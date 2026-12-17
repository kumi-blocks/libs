package cloudevent

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const dataSchemaPrefix = "urn:kumi:schema:"

var (
	typePattern      = regexp.MustCompile(`^([a-z][a-z0-9]*)\.([a-z][a-z0-9_]*)\.([a-z][a-z0-9_]*)\.v([1-9][0-9]*)$`)
	sourcePattern    = regexp.MustCompile(`^/([a-z][a-z0-9]*)$`)
	extensionPattern = regexp.MustCompile(`^[a-z0-9]{1,20}$`)
)

// TypeName is an event type split into the parts of <product>.<aggregate>.<fact>.v<major>.
type TypeName struct {
	Product   string
	Aggregate string
	Fact      string
	Major     int
}

func (n TypeName) String() string {
	return n.Product + "." + n.Aggregate + "." + n.Fact + ".v" + strconv.Itoa(n.Major)
}

// Family is the type without its major version, shared by every version of the same fact.
func (n TypeName) Family() string {
	return n.Product + "." + n.Aggregate + "." + n.Fact
}

func ParseType(eventType string) (TypeName, error) {
	parts := typePattern.FindStringSubmatch(eventType)
	if parts == nil {
		return TypeName{}, fmt.Errorf("%w: type %q is not <product>.<aggregate>.<fact>.v<major>", ErrInvalidEvent, eventType)
	}
	major, err := strconv.Atoi(parts[4])
	if err != nil {
		return TypeName{}, fmt.Errorf("%w: type %q: %w", ErrInvalidEvent, eventType, err)
	}
	return TypeName{Product: parts[1], Aggregate: parts[2], Fact: parts[3], Major: major}, nil
}

// IsSameFamily reports whether both types are valid and differ at most in the major, so a consumer of one fact takes
// every version of it and never a name the relay refuses.
func IsSameFamily(eventType, other string) bool {
	a, err := ParseType(eventType)
	if err != nil {
		return false
	}
	b, err := ParseType(other)
	return err == nil && a.Family() == b.Family()
}

func ParseSource(source string) (string, error) {
	parts := sourcePattern.FindStringSubmatch(source)
	if parts == nil {
		return "", fmt.Errorf("%w: source %q is not /<product>", ErrInvalidEvent, source)
	}
	return parts[1], nil
}

func BuildSource(product string) string {
	return "/" + product
}

// BuildDataSchema returns the identifier of the payload schema; it names the schema and is never fetched.
func BuildDataSchema(eventType string) string {
	product, _, _ := strings.Cut(eventType, ".")
	return dataSchemaPrefix + product + ":" + eventType
}

// ValidateNames checks that the type follows the naming rule and belongs to the product of the source.
func ValidateNames(source, eventType string) error {
	product, err := ParseSource(source)
	if err != nil {
		return err
	}
	name, err := ParseType(eventType)
	if err != nil {
		return err
	}
	if name.Product != product {
		return fmt.Errorf("%w: type %q does not belong to source %q", ErrInvalidEvent, eventType, source)
	}
	return nil
}

// IsValidExtensionName applies the CloudEvents rule for extension attribute names.
func IsValidExtensionName(name string) bool {
	return extensionPattern.MatchString(name)
}
