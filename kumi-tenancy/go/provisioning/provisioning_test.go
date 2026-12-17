package provisioning

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"
	"github.com/twmb/franz-go/pkg/kgo"
)

const testBlock = "kura"

var quiet = slog.New(slog.DiscardHandler)

type fakeProvisioner struct {
	calls  []tenancy.Tenant
	steps  []Step
	err    error
	waitCh bool
}

func (f *fakeProvisioner) Provision(ctx context.Context, tenant tenancy.Tenant, _ tenantsrest.BlockPlacement) ([]Step, error) {
	f.calls = append(f.calls, tenant)
	if f.waitCh {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return f.steps, f.err
}

func newRequest(block, action, schema string) tenantsrest.ProvisioningRequest {
	database := "kumi"
	return tenantsrest.ProvisioningRequest{
		RunId: tenantsrest.Id(ids.NewV7()), TenantId: tenantsrest.Id(ids.NewV7()), Block: block, Action: tenantsrest.ProvisioningRequestAction(action),
		Mode: tenantsrest.Shared, Placement: tenantsrest.BlockPlacement{Schema: schema, TopicPrefix: "kura.", Database: &database}, TenantVersion: 1, Attempt: 2,
	}
}

func newRequestEvent(t *testing.T, req tenantsrest.ProvisioningRequest) cloudevent.Event {
	t.Helper()
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return cloudevent.Event{ID: ids.NewV7(), Type: RequestedType, Subject: ids.UUID(req.TenantId).String(), Data: data}
}

func TestHandleProvisionsTheTenantOfThisBlock(t *testing.T) {
	p := &fakeProvisioner{steps: stepOrder}
	h := newHandler(testBlock, p, defaultTimeout, quiet)
	req := newRequest(testBlock, ActionProvision, "tenant_new")

	reply := h.Handle(context.Background(), newRequestEvent(t, req))
	if reply == nil || reply.Status != "completed" || reply.RunId != req.RunId || reply.TenantId != req.TenantId || reply.Attempt != 2 ||
		reply.Block != testBlock || len(reply.Steps) != 4 || reply.FailedStep != nil || reply.Error != nil {
		t.Fatalf("reply = %+v", reply)
	}
	got := p.calls[0]
	if got.ID != ids.UUID(req.TenantId) || got.Resources.Schema != "tenant_new" || got.Resources.Database != "kumi" || got.Resources.TopicPrefix != "kura." {
		t.Fatalf("tenant = %+v", got)
	}
}

func TestHandleIgnoresWhatIsNotItsRequest(t *testing.T) {
	h := newHandler(testBlock, &fakeProvisioner{}, defaultTimeout, quiet)
	other := newRequestEvent(t, newRequest("zeni", ActionProvision, "tenant_new"))
	wrongType := newRequestEvent(t, newRequest(testBlock, ActionProvision, "tenant_new"))
	wrongType.Type = CompletedType
	noTenant := newRequest(testBlock, ActionProvision, "tenant_new")
	noTenant.TenantId = tenantsrest.Id(ids.Nil)
	for name, event := range map[string]cloudevent.Event{
		"other block":  other,
		"other type":   wrongType,
		"unreadable":   {Type: RequestedType, Data: []byte(`nope`)},
		"no tenant id": newRequestEvent(t, noTenant),
	} {
		if reply := h.Handle(context.Background(), event); reply != nil {
			t.Fatalf("%s: reply = %+v", name, reply)
		}
	}
}

func TestHandleAnswersFailures(t *testing.T) {
	long := errors.New(strings.Repeat("x", 2000))
	cases := []struct {
		name     string
		req      tenantsrest.ProvisioningRequest
		p        *fakeProvisioner
		wantStep Step
		wantErr  string
		steps    int
	}{
		{"unsupported action", newRequest(testBlock, "deprovision", "tenant_new"), &fakeProvisioner{}, StepSchema, `action "deprovision" not supported`, 0},
		{"invalid schema", newRequest(testBlock, ActionProvision, "public"), &fakeProvisioner{}, StepSchema, `tenancy: schema name "public" is reserved`, 0},
		{"step error", newRequest(testBlock, ActionProvision, "tenant_new"), &fakeProvisioner{steps: []Step{StepSchema}, err: &StepError{Step: StepRLS, Err: errors.New("grant denied")}}, StepRLS, "rls: grant denied", 1},
		{"plain error picks the next step", newRequest(testBlock, ActionProvision, "tenant_new"), &fakeProvisioner{steps: []Step{StepSchema}, err: errors.New("boom")}, StepMigrations, "boom", 1},
		{"long error is cut", newRequest(testBlock, ActionProvision, "tenant_new"), &fakeProvisioner{err: long}, StepSchema, strings.Repeat("x", maxErrorLength), 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reply := newHandler(testBlock, tc.p, defaultTimeout, quiet).Handle(context.Background(), newRequestEvent(t, tc.req))
			if reply == nil || reply.Status != "failed" || reply.FailedStep == nil || *reply.FailedStep != tc.wantStep || reply.Error == nil ||
				*reply.Error != tc.wantErr || len(reply.Steps) != tc.steps {
				t.Fatalf("reply = %+v", reply)
			}
		})
	}
}

func TestHandleBoundsTheProvisioner(t *testing.T) {
	h := newHandler(testBlock, &fakeProvisioner{waitCh: true}, 10_000_000, quiet)
	reply := h.Handle(context.Background(), newRequestEvent(t, newRequest(testBlock, ActionProvision, "tenant_new")))
	if reply == nil || reply.Status != "failed" || !strings.Contains(*reply.Error, "deadline") {
		t.Fatalf("reply = %+v", reply)
	}
}

func TestFindNextStepWhenAllAreDone(t *testing.T) {
	if step := findNextStep(stepOrder); step != StepTopics {
		t.Fatalf("step = %s", step)
	}
}

func TestBuildReplyRecordKeysByTenant(t *testing.T) {
	req := newRequest(testBlock, ActionProvision, "tenant_new")
	h := newHandler(testBlock, &fakeProvisioner{steps: stepOrder}, defaultTimeout, quiet)
	for _, p := range []*fakeProvisioner{{steps: stepOrder}, {err: errors.New("boom")}} {
		h.provisioner = p
		reply := h.Handle(context.Background(), newRequestEvent(t, req))
		record, err := BuildReplyRecord("kumi/core-kura", DefaultReplyTopic, *reply)
		if err != nil {
			t.Fatal(err)
		}
		event, err := cloudevent.ParseRecord(record)
		if err != nil {
			t.Fatal(err)
		}
		tenant := ids.UUID(req.TenantId)
		wantType := CompletedType
		if p.err != nil {
			wantType = FailedType
		}
		if string(record.Key) != tenant.String() || record.Topic != DefaultReplyTopic || event.TenantID != tenant || event.Subject != tenant.String() || event.Type != wantType {
			t.Fatalf("record key %s event %+v", record.Key, event)
		}
		var decoded tenantsrest.ProvisioningReply
		if err := json.Unmarshal(event.Data, &decoded); err != nil || decoded.RunId != req.RunId {
			t.Fatalf("payload = %s err = %v", event.Data, err)
		}
	}
}

func TestBuildReplyRecordNeedsATenant(t *testing.T) {
	if _, err := BuildReplyRecord("kumi/core-kura", DefaultReplyTopic, tenantsrest.ProvisioningReply{Status: "completed"}); err == nil {
		t.Fatal("expected an error")
	}
}

func TestNewWorkerValidates(t *testing.T) {
	if _, err := NewWorker(Config{Brokers: []string{"localhost:9092"}, Source: "x"}, &fakeProvisioner{}); err == nil {
		t.Fatal("expected an error without block")
	}
	if _, err := NewWorker(Config{Block: testBlock, Brokers: []string{"localhost:9092"}, Source: "x"}, nil); err == nil {
		t.Fatal("expected an error without provisioner")
	}
	w, err := NewWorker(Config{Block: testBlock, Brokers: []string{"localhost:9092"}, Source: "x"}, &fakeProvisioner{})
	if err != nil {
		t.Fatal(err)
	}
	if w.Name() != "kura-provisioner" || w.cfg.RequestTopic != DefaultRequestTopic || w.cfg.ReplyTopic != DefaultReplyTopic || w.cfg.Timeout != defaultTimeout {
		t.Fatalf("worker = %+v", w.cfg)
	}
	if !w.handleRecord(context.Background(), &kgo.Record{Topic: DefaultRequestTopic}) {
		t.Fatal("an invalid record must be skipped and committed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestStepErrorUnwraps(t *testing.T) {
	cause := errors.New("x")
	if !errors.Is(&StepError{Step: StepSchema, Err: cause}, cause) {
		t.Fatal("cause lost")
	}
}
