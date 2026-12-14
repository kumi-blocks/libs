package errs

import (
	"encoding/json"
	"net/http"
)

const ProblemContentType = "application/problem+json"

var TypeBaseURI = "https://kumi.dev/errors/"

type Problem struct {
	Type     string       `json:"type"`
	Title    string       `json:"title"`
	Status   int          `json:"status"`
	Code     Code         `json:"code"`
	Detail   string       `json:"detail,omitempty"`
	Instance string       `json:"instance,omitempty"`
	TraceID  string       `json:"trace_id,omitempty"`
	Errors   []FieldError `json:"errors,omitempty"`
}

func ToProblem(err error, instance, traceID string) Problem {
	e, ok := As(err)
	if !ok {
		e = New(Internal, "")
	}
	return Problem{
		Type:     TypeBaseURI + string(e.def.Code),
		Title:    e.def.Title,
		Status:   e.def.Status,
		Code:     e.def.Code,
		Detail:   e.detail,
		Instance: instance,
		TraceID:  traceID,
		Errors:   e.Fields(),
	}
}

func WriteProblem(w http.ResponseWriter, p Problem) error {
	w.Header().Set("Content-Type", ProblemContentType)
	w.WriteHeader(p.Status)
	return json.NewEncoder(w).Encode(p)
}
