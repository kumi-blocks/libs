package accessaudit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

const (
	SettingsTopic       = "kiroku.settings.v1"
	SettingsUpdatedType = "kiroku.settings.updated.v1"

	watcherName      = "audit-settings-watcher"
	catchUpPollEvery = time.Second
)

var (
	ErrNotCaughtUp     = errors.New("accessaudit: still reading the audit settings")
	ErrInvalidSettings = errors.New("accessaudit: invalid kiroku.settings.updated payload")
)

// Settings is the audit setting of a tenant that Kiroku publishes, the last one per tenant kept by compaction.
type Settings struct {
	TenantID    ids.UUID   `json:"tenant_id"`
	AccessReads ReadPolicy `json:"access_reads"`
	Version     int64      `json:"version"`
}

type WatcherConfig struct {
	Brokers       []string
	Topic         string
	DefaultReads  ReadPolicy
	Logger        *slog.Logger
	ClientOptions []kgo.Opt
}

// Watcher reads the compacted settings topic from its start, without a consumer group, so that every replica knows
// the policy of every tenant. Ready fails until it read the topic up to where it ended when Run started.
type Watcher struct {
	client       *kgo.Client
	admin        *kadm.Client
	topic        string
	defaultReads ReadPolicy
	logger       *slog.Logger
	ready        atomic.Bool
	pending      map[int32]int64

	mu       sync.RWMutex
	settings map[ids.UUID]Settings
}

func NewWatcher(cfg WatcherConfig) (*Watcher, error) {
	if len(cfg.Brokers) == 0 {
		return nil, errors.New("accessaudit: the settings watcher needs brokers")
	}
	if cfg.Topic == "" {
		cfg.Topic = SettingsTopic
	}
	if cfg.DefaultReads == "" {
		cfg.DefaultReads = ReadsSensitive
	}
	if _, err := ParseReadPolicy(string(cfg.DefaultReads)); err != nil {
		return nil, err
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	opts := []kgo.Opt{
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ConsumeTopics(cfg.Topic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
	}
	client, err := kgo.NewClient(append(opts, cfg.ClientOptions...)...)
	if err != nil {
		return nil, err
	}
	return &Watcher{
		client: client, admin: kadm.NewClient(client), topic: cfg.Topic, defaultReads: cfg.DefaultReads,
		logger: cfg.Logger.With("component", watcherName, "topic", cfg.Topic), settings: map[ids.UUID]Settings{},
	}, nil
}

func (w *Watcher) Name() string { return watcherName }

// Ready is an app.ReadinessCheck.
func (w *Watcher) Ready(context.Context) error {
	if !w.ready.Load() {
		return ErrNotCaughtUp
	}
	return nil
}

// ReadPolicy answers the policy Kiroku published for the tenant, or the default for a tenant it has none of.
func (w *Watcher) ReadPolicy(tenantID ids.UUID) ReadPolicy {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if s, ok := w.settings[tenantID]; ok {
		return s.AccessReads
	}
	return w.defaultReads
}

func (w *Watcher) Run(ctx context.Context) error {
	defer w.client.Close()
	for {
		if w.pending == nil {
			w.loadPending(ctx)
		}
		fetches := w.poll(ctx)
		if ctx.Err() != nil || fetches.IsClientClosed() {
			return nil
		}
		fetches.EachError(func(_ string, partition int32, err error) {
			if !errors.Is(err, context.DeadlineExceeded) {
				w.logger.WarnContext(ctx, "fetch failed", "partition", partition, "error", err)
			}
		})
		fetches.EachRecord(func(record *kgo.Record) {
			if err := w.applyRecord(record); err != nil {
				w.logger.WarnContext(ctx, "invalid audit settings record skipped", "partition", record.Partition, "offset", record.Offset, "error", err)
			}
			w.markRead(ctx, record)
		})
	}
}

func (w *Watcher) poll(ctx context.Context) kgo.Fetches {
	if w.ready.Load() {
		return w.client.PollFetches(ctx)
	}
	pollCtx, cancel := context.WithTimeout(ctx, catchUpPollEvery)
	defer cancel()
	return w.client.PollFetches(pollCtx)
}

func (w *Watcher) loadPending(ctx context.Context) {
	starts, err := w.admin.ListStartOffsets(ctx, w.topic)
	if err == nil {
		err = starts.Error()
	}
	ends, endErr := w.admin.ListEndOffsets(ctx, w.topic)
	if endErr == nil {
		endErr = ends.Error()
	}
	if err = errors.Join(err, endErr); err != nil {
		w.logger.WarnContext(ctx, "list audit settings offsets failed", "error", err)
		return
	}
	pending := map[int32]int64{}
	ends.Each(func(end kadm.ListedOffset) {
		if start, ok := starts.Lookup(end.Topic, end.Partition); !ok || start.Offset < end.Offset {
			pending[end.Partition] = end.Offset
		}
	})
	w.pending = pending
	w.markReadyIfCaughtUp(ctx)
}

func (w *Watcher) markRead(ctx context.Context, record *kgo.Record) {
	if end, ok := w.pending[record.Partition]; ok && record.Offset+1 >= end {
		delete(w.pending, record.Partition)
		w.markReadyIfCaughtUp(ctx)
	}
}

func (w *Watcher) markReadyIfCaughtUp(ctx context.Context) {
	if w.pending != nil && len(w.pending) == 0 && !w.ready.Swap(true) {
		w.mu.RLock()
		count := len(w.settings)
		w.mu.RUnlock()
		w.logger.InfoContext(ctx, "audit settings caught up", "tenants", count)
	}
}

// applyRecord applies one settings record: a null value removes the tenant, any other value is its whole setting,
// kept only when its version is newer than the one already known.
func (w *Watcher) applyRecord(record *kgo.Record) error {
	tenantID, err := parseKeyTenant(record.Key)
	if err != nil {
		return err
	}
	if record.Value == nil {
		w.mu.Lock()
		delete(w.settings, tenantID)
		w.mu.Unlock()
		return nil
	}
	event, err := cloudevent.ParseRecord(record)
	if err != nil {
		return err
	}
	if event.Type != SettingsUpdatedType {
		return fmt.Errorf("%w: type %q", ErrInvalidSettings, event.Type)
	}
	s, err := ParseSettings(event.Data)
	if err != nil {
		return err
	}
	if s.TenantID != tenantID {
		return fmt.Errorf("%w: settings of tenant %s under key %q", ErrInvalidSettings, s.TenantID, record.Key)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if known, ok := w.settings[tenantID]; !ok || s.Version > known.Version {
		w.settings[tenantID] = s
	}
	return nil
}

func ParseSettings(data []byte) (Settings, error) {
	var s Settings
	if err := json.Unmarshal(data, &s); err != nil {
		return Settings{}, fmt.Errorf("%w: %w", ErrInvalidSettings, err)
	}
	if s.TenantID.IsNil() || s.AccessReads == "" {
		return Settings{}, fmt.Errorf("%w: tenant_id and access_reads are required", ErrInvalidSettings)
	}
	return s, nil
}

func parseKeyTenant(key []byte) (ids.UUID, error) {
	raw, _, _ := strings.Cut(string(key), ":")
	tenantID, err := ids.Parse(raw)
	if err != nil || tenantID.IsNil() {
		return ids.Nil, fmt.Errorf("%w: key %q is not <tenant>:<tenant>", ErrInvalidSettings, key)
	}
	return tenantID, nil
}

// BuildSettingsRecord is the record Kiroku is expected to publish; tests and fakes use it.
func BuildSettingsRecord(topic string, eventID ids.UUID, s Settings) *kgo.Record {
	value, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	header := func(k, v string) kgo.RecordHeader { return kgo.RecordHeader{Key: k, Value: []byte(v)} }
	return &kgo.Record{
		Topic: topic,
		Key:   []byte(BuildSettingsKey(s.TenantID)),
		Value: value,
		Headers: []kgo.RecordHeader{
			header(cloudevent.HeaderSpecVersion, cloudevent.SpecVersion),
			header(cloudevent.HeaderID, eventID.String()),
			header(cloudevent.HeaderSource, cloudevent.BuildSource("kiroku")),
			header(cloudevent.HeaderType, SettingsUpdatedType),
			header(cloudevent.HeaderTime, time.Now().UTC().Format(time.RFC3339Nano)),
			header(cloudevent.HeaderTenantID, s.TenantID.String()),
			header(cloudevent.HeaderContentType, cloudevent.DefaultContentType),
		},
	}
}

// BuildSettingsKey is the key of the settings of a tenant: a null value under it removes the tenant.
func BuildSettingsKey(tenantID ids.UUID) string {
	return cloudevent.BuildPartitionKey(tenantID, tenantID.String())
}
