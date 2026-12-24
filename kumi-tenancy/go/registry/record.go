// Package registry is the tenant registry of a product (ADR 02, ADR 09 section 4, ADR 13): the state of every tenant
// in memory, fed by kanri.tenant.v1 or by a file, checked on every request without calling the control plane.
package registry

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const (
	DefaultTopic = "kanri.tenant.v1"
	// CheckpointKey is the record key of the heartbeat Kanri publishes on the tenant topic.
	CheckpointKey = "_checkpoint"
	// CheckpointType is the CloudEvents type of the heartbeat.
	CheckpointType = "kanri.registry.checkpointed.v1"
)

type PlanRef struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

// Record is the whole state of one tenant, the body of every kanri.tenant.* event and one entry of the BYOC file.
// Products is what the tenant bought. A nil Extensions is a record older than ADR 41, which lists the extensions among
// the products; an extension missing from a block that is there is off.
type Record struct {
	TenantID     ids.UUID                       `json:"tenant_id"`
	Version      int64                          `json:"version"`
	Status       tenancy.Status                 `json:"status"`
	StatusReason *string                        `json:"status_reason"`
	Kind         tenancy.Kind                   `json:"kind,omitempty"`
	Products     map[string]tenancy.Entitlement `json:"products"`
	Extensions   map[string]Extension           `json:"extensions,omitzero"`
	Plan         *PlanRef                       `json:"plan,omitempty"`
	Erasure      *Erasure                       `json:"erasure,omitempty"`
	UpdatedAt    time.Time                      `json:"updated_at"`
}

// Checkpoint is the heartbeat body: how many tenants the topic holds and the digest of their versions.
type Checkpoint struct {
	PublishedAt time.Time `json:"published_at"`
	Tenants     int       `json:"tenants"`
	Digest      string    `json:"digest"`
}

func ParseRecord(raw []byte) (Record, error) {
	var r Record
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&r); err != nil {
		return Record{}, fmt.Errorf("registry: decode record: %w", err)
	}
	if err := r.Validate(); err != nil {
		return Record{}, err
	}
	r.Kind = r.readKind()
	return r, nil
}

// IsExtensionOn is the switch of an extension in the last known state, for the loops that run per tenant. It does not
// look at how old the registry is, as Admits does.
func (r Record) IsExtensionOn(extension string, at time.Time) bool {
	if r.Extensions == nil {
		_, ok := r.Products[extension]
		return ok
	}
	return r.Extensions[extension].IsOn(at)
}

func (r Record) readKind() tenancy.Kind {
	if r.Kind == "" {
		return tenancy.KindSaaS
	}
	return r.Kind
}

func (r Record) Validate() error {
	switch {
	case r.TenantID.IsNil():
		return errors.New("registry: record has no tenant_id")
	case r.Version < 1:
		return fmt.Errorf("registry: tenant %s has version %d, expected 1 or more", r.TenantID, r.Version)
	case !r.Status.IsKnown():
		return fmt.Errorf("registry: tenant %s has unknown status %q", r.TenantID, r.Status)
	case !r.readKind().IsKnown():
		return fmt.Errorf("registry: tenant %s has unknown kind %q", r.TenantID, r.Kind)
	}
	if err := r.validateErasure(); err != nil {
		return fmt.Errorf("registry: tenant %s: %w", r.TenantID, err)
	}
	for product := range r.Products {
		if product == "" {
			return fmt.Errorf("registry: tenant %s has a product with no name", r.TenantID)
		}
	}
	for name, extension := range r.Extensions {
		if name == "" {
			return fmt.Errorf("registry: tenant %s has an extension with no name", r.TenantID)
		}
		if err := extension.validate(); err != nil {
			return fmt.Errorf("registry: extension %s of tenant %s: %w", name, r.TenantID, err)
		}
	}
	return nil
}

func ParseCheckpoint(raw []byte) (Checkpoint, error) {
	var c Checkpoint
	if err := json.Unmarshal(raw, &c); err != nil {
		return Checkpoint{}, fmt.Errorf("registry: decode checkpoint: %w", err)
	}
	if _, err := ParseDigest(c.Digest); err != nil {
		return Checkpoint{}, err
	}
	if c.Tenants < 0 {
		return Checkpoint{}, fmt.Errorf("registry: checkpoint has %d tenants", c.Tenants)
	}
	return c, nil
}

// HashVersion is the share of one tenant in the digest: the first 8 bytes of sha256(tid ‖ version), with the tid in
// its 16 bytes and the version in 8 bytes big-endian. The digest is the XOR of the shares, so it is kept up to date by
// XOR-ing the old share out and the new one in.
func HashVersion(tenantID ids.UUID, version int64) uint64 {
	var buf [24]byte
	copy(buf[:16], tenantID[:])
	binary.BigEndian.PutUint64(buf[16:], uint64(version)) //nolint:gosec // the hash takes the bits, whatever the sign
	sum := sha256.Sum256(buf[:])
	return binary.BigEndian.Uint64(sum[:8])
}

func FormatDigest(d uint64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], d)
	return hex.EncodeToString(buf[:])
}

func ParseDigest(s string) (uint64, error) {
	raw, err := hex.DecodeString(s)
	if err != nil || len(raw) != 8 {
		return 0, fmt.Errorf("registry: digest %q is not 16 hex digits", s)
	}
	return binary.BigEndian.Uint64(raw), nil
}

// ParseKeyTenant reads the tenant id of a record key, <tid>:<aggregate_id> (ADR 08) or a bare tid.
func ParseKeyTenant(key []byte) (ids.UUID, error) {
	head, _, _ := bytes.Cut(key, []byte(":"))
	id, err := ids.Parse(string(head))
	if err != nil || id.IsNil() {
		return ids.Nil, fmt.Errorf("registry: record key %q has no tenant id", key)
	}
	return id, nil
}
