package errs

import (
	"errors"
	"fmt"
	"regexp"
	"sync"
)

type Code string

type Definition struct {
	Code     Code
	Name     string
	Status   int
	GRPCCode int
	Title    string
}

type FieldError struct {
	Field   string `json:"field"`
	Code    Code   `json:"code"`
	Message string `json:"message,omitempty"`
}

var codePattern = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[0-9]{4}$`)

var (
	registryMu sync.RWMutex
	registry   = map[Code]Definition{}
)

func Define(code, name string, status, grpcCode int, title string) Definition {
	if !codePattern.MatchString(code) {
		panic(fmt.Sprintf("errs: invalid code %q, expected <PREFIX>-<NNNN>", code))
	}
	def := Definition{Code: Code(code), Name: name, Status: status, GRPCCode: grpcCode, Title: title}
	registryMu.Lock()
	defer registryMu.Unlock()
	if existing, ok := registry[def.Code]; ok {
		panic(fmt.Sprintf("errs: code %s already defined as %s", code, existing.Name))
	}
	registry[def.Code] = def
	return def
}

func Lookup(code Code) (Definition, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	def, ok := registry[code]
	return def, ok
}

type Error struct {
	def    Definition
	detail string
	fields []FieldError
	cause  error
}

func New(def Definition, detail string) *Error {
	return &Error{def: def, detail: detail}
}

func Newf(def Definition, format string, args ...any) *Error {
	return &Error{def: def, detail: fmt.Sprintf(format, args...)}
}

func Wrap(def Definition, cause error, detail string) *Error {
	return &Error{def: def, detail: detail, cause: cause}
}

func (e *Error) WithFields(fields ...FieldError) *Error {
	clone := *e
	clone.fields = append(append([]FieldError(nil), e.fields...), fields...)
	return &clone
}

func (e *Error) Definition() Definition { return e.def }

func (e *Error) Code() Code { return e.def.Code }

func (e *Error) Detail() string { return e.detail }

func (e *Error) Fields() []FieldError { return append([]FieldError(nil), e.fields...) }

func (e *Error) Error() string {
	msg := string(e.def.Code) + " " + e.def.Name
	if e.detail != "" {
		msg += ": " + e.detail
	}
	if e.cause != nil {
		msg += ": " + e.cause.Error()
	}
	return msg
}

func (e *Error) Unwrap() error { return e.cause }

func (e *Error) Is(target error) bool {
	var t *Error
	if errors.As(target, &t) {
		return t.def.Code == e.def.Code
	}
	return false
}

func As(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}

func HasCode(err error, def Definition) bool {
	e, ok := As(err)
	return ok && e.def.Code == def.Code
}
