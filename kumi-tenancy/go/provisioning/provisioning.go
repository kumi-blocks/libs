package provisioning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"
)

const (
	DefaultRequestTopic = "hashira.provisioning.v1"
	DefaultReplyTopic   = "hashira.provisioning.replies.v1"
	RequestedType       = "hashira.provisioning.requested.v1"
	CompletedType       = "hashira.provisioning.completed.v1"
	FailedType          = "hashira.provisioning.failed.v1"
	ActionProvision     = "provision"

	maxErrorLength = 1000
)

type Step = tenantsrest.ProvisioningStep

const (
	StepSchema     Step = "schema"
	StepMigrations Step = "migrations"
	StepRLS        Step = "rls"
	StepTopics     Step = "topics"
)

var stepOrder = []Step{StepSchema, StepMigrations, StepRLS, StepTopics}

// Provisioner prepares one tenant in a block. It must be idempotent: Hashira resends a request
// until it gets a reply, so the same tenant arrives more than once. It returns the steps done, in order.
type Provisioner interface {
	Provision(ctx context.Context, tenant tenancy.Tenant, placement tenantsrest.BlockPlacement) ([]Step, error)
}

type StepError struct {
	Step Step
	Err  error
}

func (e *StepError) Error() string { return fmt.Sprintf("%s: %v", e.Step, e.Err) }

func (e *StepError) Unwrap() error { return e.Err }

type Handler struct {
	block       string
	provisioner Provisioner
	timeout     time.Duration
	logger      *slog.Logger
}

func newHandler(block string, provisioner Provisioner, timeout time.Duration, logger *slog.Logger) *Handler {
	return &Handler{block: block, provisioner: provisioner, timeout: timeout, logger: logger}
}

// Handle answers one provisioning request. It returns nil when the event is not a request for this block.
func (h *Handler) Handle(ctx context.Context, event cloudevent.Event) *tenantsrest.ProvisioningReply {
	if !isRequest(event.Type) {
		return nil
	}
	var req tenantsrest.ProvisioningRequest
	if err := json.Unmarshal(event.Data, &req); err != nil {
		h.logger.WarnContext(ctx, "unreadable provisioning request skipped", "event_id", event.ID.String(), "error", err)
		return nil
	}
	if req.Block != h.block {
		return nil
	}
	tenantID := ids.UUID(req.TenantId)
	if tenantID.IsNil() || ids.UUID(req.RunId).IsNil() {
		h.logger.WarnContext(ctx, "provisioning request without tenant or run skipped", "event_id", event.ID.String())
		return nil
	}
	reply := &tenantsrest.ProvisioningReply{RunId: req.RunId, TenantId: req.TenantId, Block: req.Block, Attempt: req.Attempt, Steps: []Step{}}
	if req.Action != ActionProvision {
		return markFailed(reply, StepSchema, fmt.Errorf("action %q not supported", req.Action))
	}
	if err := tenancy.ValidateSchema(req.Placement.Schema); err != nil {
		return markFailed(reply, StepSchema, err)
	}
	tenant := tenancy.Tenant{ID: tenantID, Resources: tenancy.Resources{
		Schema: req.Placement.Schema, Database: readString(req.Placement.Database), TopicPrefix: req.Placement.TopicPrefix, Bucket: readString(req.Placement.Bucket),
	}}
	provisionCtx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	started := time.Now()
	steps, err := h.provisioner.Provision(provisionCtx, tenant, req.Placement)
	reply.Steps = append(reply.Steps, steps...)
	if err != nil {
		h.logger.ErrorContext(ctx, "tenant provisioning failed", "tenant_id", tenantID.String(), "block", h.block, "run_id", ids.UUID(req.RunId).String(), "attempt", req.Attempt, "error", err)
		var stepErr *StepError
		if errors.As(err, &stepErr) {
			return markFailed(reply, stepErr.Step, err)
		}
		return markFailed(reply, findNextStep(steps), err)
	}
	reply.Status = tenantsrest.ProvisioningReplyStatus("completed")
	h.logger.InfoContext(ctx, "tenant provisioned", "tenant_id", tenantID.String(), "block", h.block, "db_schema", tenant.Resources.Schema,
		"run_id", ids.UUID(req.RunId).String(), "attempt", req.Attempt, "duration_ms", time.Since(started).Milliseconds())
	return reply
}

func isRequest(eventType string) bool {
	return eventType == RequestedType || strings.HasPrefix(eventType, "hashira.provisioning.requested.v")
}

func markFailed(reply *tenantsrest.ProvisioningReply, step Step, err error) *tenantsrest.ProvisioningReply {
	message := err.Error()
	if len(message) > maxErrorLength {
		message = message[:maxErrorLength]
	}
	reply.Status = tenantsrest.ProvisioningReplyStatus("failed")
	reply.FailedStep = &step
	reply.Error = &message
	return reply
}

func findNextStep(done []Step) Step {
	for _, step := range stepOrder {
		if !slices.Contains(done, step) {
			return step
		}
	}
	return StepTopics
}

func readString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
