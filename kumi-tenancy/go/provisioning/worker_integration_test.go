//go:build integration

package provisioning

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/kumi-blocks/libs/kumi-testkit/go/kafkatest"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"
	"github.com/twmb/franz-go/pkg/kgo"
)

func TestWorkerRepliesToEveryRequestOfItsBlock(t *testing.T) {
	ctx := context.Background()
	broker, err := kafkatest.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(broker.Terminate)
	if err = broker.CreateTopics(ctx, 3, DefaultRequestTopic, DefaultReplyTopic); err != nil {
		t.Fatal(err)
	}
	startWorker(t, broker.Seeds, &fakeProvisioner{steps: stepOrder})

	producer, err := kgo.NewClient(kgo.SeedBrokers(broker.Seeds...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(producer.Close)
	platform := ids.NewV7()
	req := newRequest(testBlock, ActionProvision, "tenant_new")
	for _, r := range []tenantsrest.ProvisioningRequest{newRequest("zeni", ActionProvision, "tenant_zeni"), req, req} {
		produceRequest(t, producer, platform, r)
	}

	for _, record := range broker.ReadRecords(t, DefaultReplyTopic, 2) {
		tenant := ids.UUID(req.TenantId).String()
		headers := kafkatest.ReadHeaders(record)
		if string(record.Key) != tenant || headers[cloudevent.HeaderType] != CompletedType || headers[cloudevent.HeaderTenantID] != tenant || headers[cloudevent.HeaderSubject] != tenant {
			t.Fatalf("key = %s headers = %v", record.Key, headers)
		}
		var reply tenantsrest.ProvisioningReply
		if err := json.Unmarshal(record.Value, &reply); err != nil || reply.RunId != req.RunId || reply.Status != "completed" {
			t.Fatalf("reply = %s err = %v", record.Value, err)
		}
	}
}

func startWorker(t *testing.T, seeds []string, p Provisioner) {
	t.Helper()
	w, err := NewWorker(Config{Block: testBlock, Brokers: seeds, Source: "kumi/core-kura", Logger: quiet}, p)
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- w.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		if runErr := <-stopped; runErr != nil {
			t.Error(runErr)
		}
	})
}

func produceRequest(t *testing.T, producer *kgo.Client, platform ids.UUID, req tenantsrest.ProvisioningRequest) {
	t.Helper()
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	record, err := cloudevent.BuildRecord("kumi/platform-hashira", outbox.Message{
		ID: ids.NewV7(), TenantID: platform, AggregateType: "provisioning", AggregateID: ids.UUID(req.TenantId).String(),
		EventType: RequestedType, Topic: DefaultRequestTopic, Payload: payload, CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := producer.ProduceSync(context.Background(), record).FirstErr(); err != nil {
		t.Fatal(err)
	}
}
