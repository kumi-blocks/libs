package cloudevent

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type structuredEvent struct {
	SpecVersion     string          `json:"specversion"`
	ID              string          `json:"id"`
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	Subject         string          `json:"subject,omitempty"`
	Time            string          `json:"time,omitempty"`
	DataContentType string          `json:"datacontenttype,omitempty"`
	DataSchema      string          `json:"dataschema,omitempty"`
	Data            json.RawMessage `json:"data,omitempty"`
	DataBase64      []byte          `json:"data_base64,omitempty"`
}

// MarshalStructured returns the structured mode event sent to clients by webhook and pull. It carries only the
// public attributes: the tenant, the aggregate and the actor stay internal.
func MarshalStructured(event Event) ([]byte, error) {
	out := structuredEvent{
		SpecVersion:     SpecVersion,
		ID:              event.ID.String(),
		Source:          event.Source,
		Type:            event.Type,
		Subject:         event.Subject,
		DataContentType: event.DataContentType,
		DataSchema:      event.DataSchema,
	}
	if !event.Time.IsZero() {
		out.Time = event.Time.UTC().Format(time.RFC3339Nano)
	}
	if out.DataSchema == "" {
		out.DataSchema = BuildDataSchema(event.Type)
	}
	switch {
	case len(event.Data) == 0:
	case isJSONContentType(event.DataContentType):
		if !json.Valid(event.Data) {
			return nil, fmt.Errorf("%w: data is not valid JSON", ErrInvalidEvent)
		}
		out.Data = event.Data
	default:
		out.DataBase64 = event.Data
	}
	return json.Marshal(out)
}

func isJSONContentType(contentType string) bool {
	mediaType, _, _ := strings.Cut(contentType, ";")
	mediaType = strings.TrimSpace(mediaType)
	return mediaType == "" || mediaType == DefaultContentType || strings.HasSuffix(mediaType, "+json")
}
