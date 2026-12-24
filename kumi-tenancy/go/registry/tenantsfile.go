package registry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

func ReadFile(path string) ([]Record, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("registry: read tenants file: %w", err)
	}
	records, err := ParseFile(raw)
	if err != nil {
		return nil, fmt.Errorf("%w (%s)", err, path)
	}
	return records, nil
}

// ParseFile parses a tenants file: a JSON array of records, each one validated, no tenant twice.
func ParseFile(raw []byte) ([]Record, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("registry: tenants file is not a JSON array: %w", err)
	}
	records := make([]Record, 0, len(items))
	for i, item := range items {
		rec, err := ParseRecord(item)
		if err != nil {
			return nil, fmt.Errorf("registry: tenants file, entry %d: %w", i, err)
		}
		records = append(records, rec)
	}
	if err := checkUniqueTenants(records); err != nil {
		return nil, err
	}
	return records, nil
}

// EncodeFile is the only writer of a tenants file. The license holds the hash of these bytes (ADR 39 section 2), so
// the same records always give the same bytes: tenants by id, map keys sorted, times in UTC, no limits written as null.
// The file never has a kind: with byoc in it, the products of the customer would skip its own tenant.
func EncodeFile(records []Record) ([]byte, error) {
	normalized := make([]Record, 0, len(records))
	for _, rec := range records {
		if err := rec.Validate(); err != nil {
			return nil, err
		}
		if kind := rec.readKind(); kind != tenancy.KindSaaS {
			return nil, fmt.Errorf("registry: tenant %s is %s, and a tenants file has no kind", rec.TenantID, kind)
		}
		if rec.Erasure != nil {
			return nil, fmt.Errorf("registry: tenant %s has an erasure, and a tenants file has none", rec.TenantID)
		}
		normalized = append(normalized, normalizeForFile(rec))
	}
	if err := checkUniqueTenants(normalized); err != nil {
		return nil, err
	}
	slices.SortFunc(normalized, func(a, b Record) int { return bytes.Compare(a.TenantID[:], b.TenantID[:]) })
	raw, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("registry: encode tenants file: %w", err)
	}
	return append(raw, '\n'), nil
}

func checkUniqueTenants(records []Record) error {
	seen := make(map[ids.UUID]bool, len(records))
	for _, rec := range records {
		if seen[rec.TenantID] {
			return fmt.Errorf("registry: tenants file has tenant %s twice", rec.TenantID)
		}
		seen[rec.TenantID] = true
	}
	return nil
}

func normalizeForFile(rec Record) Record {
	rec.Kind = ""
	rec.UpdatedAt = rec.UpdatedAt.UTC()
	products := make(map[string]tenancy.Entitlement, len(rec.Products))
	for name, entitlement := range rec.Products {
		entitlement.ResourceLimits = normalizeLimits(entitlement.ResourceLimits)
		products[name] = entitlement
	}
	rec.Products = products
	if rec.Extensions == nil {
		return rec
	}
	extensions := make(map[string]Extension, len(rec.Extensions))
	for name, extension := range rec.Extensions {
		extension.ResourceLimits = normalizeLimits(extension.ResourceLimits)
		extension.Windows = normalizeWindows(extension)
		extensions[name] = extension
	}
	rec.Extensions = extensions
	return rec
}

func normalizeLimits(limits map[string]int64) map[string]int64 {
	if limits == nil {
		return map[string]int64{}
	}
	return limits
}

func normalizeWindows(extension Extension) []Window {
	if extension.AlwaysOn {
		return nil
	}
	windows := make([]Window, 0, len(extension.Windows))
	for _, w := range extension.Windows {
		w.From = w.From.UTC()
		if w.To != nil {
			to := w.To.UTC()
			w.To = &to
		}
		windows = append(windows, w)
	}
	return windows
}
