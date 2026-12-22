package cloudevent

import (
	"errors"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

var ErrInvalidEvent = errors.New("cloudevent: invalid event")

const (
	SpecVersion        = "1.0"
	DefaultContentType = "application/json"

	HeaderContentType      = "content-type"
	HeaderSpecVersion      = "ce_specversion"
	HeaderID               = "ce_id"
	HeaderSource           = "ce_source"
	HeaderType             = "ce_type"
	HeaderTime             = "ce_time"
	HeaderSubject          = "ce_subject"
	HeaderDataSchema       = "ce_dataschema"
	HeaderTenantID         = "ce_tenantid"
	HeaderAggregateType    = "ce_aggregatetype"
	HeaderAggregateVersion = "ce_aggregateversion"
	HeaderActorID          = "ce_actorid"
	HeaderActorType        = "ce_actortype"

	// HeaderOperator marks a fact a Kumi operator caused. It has no ce_ prefix because BuildRecord drops the ce_ headers
	// a product sets.
	HeaderOperator = "kumi_operator"
	OperatorValue  = "true"
)

type Event struct {
	ID               ids.UUID
	Source           string
	Type             string
	Subject          string
	Time             time.Time
	DataSchema       string
	TenantID         ids.UUID
	AggregateType    string
	AggregateVersion int64
	Actor            Actor
	DataContentType  string
	Data             []byte
}
