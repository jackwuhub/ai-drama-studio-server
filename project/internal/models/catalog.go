// Package models contains the trusted model-catalog domain boundary. HTTP
// authentication, upstream transport and persistence are intentionally outside it.
package models

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"sort"
	"strings"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

const MaxCatalogBytes = 2 << 20

// Snapshot retains the complete upstream payload for operator-only persistence.
// Never serialize Snapshot into a user or platform-Key response.
type Snapshot struct {
	RequestAssociations RequestAssociationReport // derived, operator-only; raw payload stays unchanged
	CatalogVersion      string
	SourceScope         string // opaque internal credential/group reference, never the token
	Payload             json.RawMessage
	SHA256              string
	FetchedAt           time.Time // local fetch time, NOT the upstream price effective time
	Models              map[string]json.RawMessage
}

// ImportSnapshot accepts a bounded successful upstream response. The caller must
// authenticate the operator, fetch from a fixed trusted origin using a server-side
// credential, and save the snapshot transactionally. Import never publishes models.
func ImportSnapshot(payload []byte, sourceScope string, fetchedAt time.Time) (Snapshot, error) {
	if len(payload) == 0 || len(payload) > MaxCatalogBytes || !validIdentifier(sourceScope, 120) || fetchedAt.IsZero() {
		return Snapshot{}, errors.New("invalid catalog metadata or size")
	}
	var envelope struct {
		CatalogVersion string            `json:"catalog_version"`
		Models         []json.RawMessage `json:"models"`
	}
	if err := strictJSON(payload, &envelope); err != nil {
		return Snapshot{}, fmt.Errorf("invalid catalog JSON: %w", err)
	}
	if len(payload) == 0 || bytes.TrimSpace(payload)[0] != '{' {
		return Snapshot{}, errors.New("catalog root must be an object")
	}
	if len(envelope.Models) == 0 || len(envelope.Models) > 10000 || len(envelope.CatalogVersion) > 256 {
		return Snapshot{}, errors.New("invalid catalog version or models")
	}
	var root any
	if err := json.Unmarshal(payload, &root); err != nil || containsCredential(root) {
		return Snapshot{}, errors.New("catalog contains credential-like data")
	}
	models := make(map[string]json.RawMessage, len(envelope.Models))
	for _, raw := range envelope.Models {
		if len(raw) == 0 || bytes.TrimSpace(raw)[0] != '{' {
			return Snapshot{}, errors.New("catalog model must be an object")
		}
		var item struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &item); err != nil || !validIdentifier(item.ID, 200) {
			return Snapshot{}, errors.New("catalog model lacks a valid id")
		}
		if _, exists := models[item.ID]; exists {
			return Snapshot{}, errors.New("duplicate catalog model id")
		}
		models[item.ID] = append(json.RawMessage(nil), raw...)
	}
	var canonical bytes.Buffer
	if err := json.Compact(&canonical, payload); err != nil {
		return Snapshot{}, err
	}
	sum := sha256.Sum256(canonical.Bytes())
	return Snapshot{CatalogVersion: envelope.CatalogVersion, SourceScope: sourceScope,
		Payload: append(json.RawMessage(nil), canonical.Bytes()...), SHA256: hex.EncodeToString(sum[:]),
		FetchedAt: fetchedAt.UTC(), Models: models}, nil
}

func strictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing JSON")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("trailing or invalid JSON")
	}
	return nil
}

func validIdentifier(s string, max int) bool {
	if s == "" || len(s) > max || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if r < 0x21 || r == 0x7f {
			return false
		}
	}
	return true
}

func containsCredential(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, item := range x {
			n := strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(k))
			if strings.Contains(n, "apikey") || strings.Contains(n, "secret") || strings.Contains(n, "password") || strings.Contains(n, "authorization") || strings.Contains(n, "accesstoken") || strings.Contains(n, "refreshtoken") || strings.Contains(n, "credential") {
				return true
			}
			if containsCredential(item) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if containsCredential(item) {
				return true
			}
		}
	}
	return false
}

// Change is a review hint only. Missing models are NOT automatically retired.
type Change struct{ ModelID, Kind string }

func Diff(previous, current Snapshot) []Change {
	var out []Change
	for id, now := range current.Models {
		old, exists := previous.Models[id]
		if !exists {
			out = append(out, Change{id, "added"})
			continue
		}
		if !equalCatalogJSON(old, now) {
			out = append(out, Change{id, "changed"})
		}
	}
	for id := range previous.Models {
		if _, exists := current.Models[id]; !exists {
			out = append(out, Change{id, "missing_from_snapshot"})
		}
	}
	// Stable order simplifies operator review and testing.
	sortChanges(out)
	return out
}

func equalCatalogJSON(before, after json.RawMessage) bool {
	if len(before) == 0 || len(after) == 0 {
		return len(before) == len(after)
	}
	var a, b any
	left, right := json.NewDecoder(bytes.NewReader(before)), json.NewDecoder(bytes.NewReader(after))
	left.UseNumber()
	right.UseNumber()
	if left.Decode(&a) != nil || right.Decode(&b) != nil || left.Decode(new(any)) != io.EOF || right.Decode(new(any)) != io.EOF {
		return false
	}
	return equalCatalogJSONValues(a, b)
}

func equalCatalogJSONValues(before, after any) bool {
	switch old := before.(type) {
	case map[string]any:
		now, ok := after.(map[string]any)
		if !ok || len(old) != len(now) {
			return false
		}
		for key, value := range old {
			if next, exists := now[key]; !exists || !equalCatalogJSONValues(value, next) {
				return false
			}
		}
		return true
	case []any:
		now, ok := after.([]any)
		if !ok || len(old) != len(now) {
			return false
		}
		for i, value := range old {
			if !equalCatalogJSONValues(value, now[i]) {
				return false
			}
		}
		return true
	case json.Number:
		now, ok := after.(json.Number)
		if !ok {
			return false
		}
		if old == now {
			return true
		}
		a, aOK := new(big.Rat).SetString(old.String())
		b, bOK := new(big.Rat).SetString(now.String())
		return aOK && bOK && a.Cmp(b) == 0
	default:
		return before == after
	}
}

type CatalogChanges struct {
	CurrentSnapshotID  *string              `json:"current_snapshot_id"`
	PreviousSnapshotID *string              `json:"previous_snapshot_id"`
	Changes            []CatalogModelChange `json:"changes"`
	SyncNotices        []CatalogSyncNotice  `json:"sync_notices,omitempty"`
}

type CatalogModelChange struct {
	Published      bool                  `json:"published"`
	SourceScope    string                `json:"source_scope,omitempty"`
	Kind           string                `json:"kind"`
	ModelID        string                `json:"model_id"`
	Fields         []CatalogFieldChange  `json:"fields"`
	ID             string                `json:"id,omitempty"`
	SnapshotID     string                `json:"snapshot_id,omitempty"`
	ObservedAt     *time.Time            `json:"observed_at,omitempty"`
	BeforePricing  *CatalogChangePricing `json:"before_pricing,omitempty"`
	AfterPricing   *CatalogChangePricing `json:"after_pricing,omitempty"`
	CurrentPricing *CatalogChangePricing `json:"current_pricing,omitempty"`
	beforeSpec     json.RawMessage
	afterSpec      json.RawMessage
	currentSpec    json.RawMessage
}

type CatalogChangePricing struct {
	BillingUnit   pricing.Unit         `json:"billing_unit"`
	ChannelPrices []AICostChannelPrice `json:"channel_prices"`
}

type CatalogFieldChange struct {
	Field  string          `json:"field"`
	Before json.RawMessage `json:"before"`
	After  json.RawMessage `json:"after"`
}

func diffCatalogModels(previous, current Snapshot) []CatalogModelChange {
	changes := Diff(previous, current)
	out := make([]CatalogModelChange, 0, len(changes))
	for _, change := range changes {
		kind := change.Kind
		if kind == "missing_from_snapshot" {
			kind = "removed"
		}
		var before, after map[string]json.RawMessage
		if raw := previous.Models[change.ModelID]; raw != nil {
			_ = json.Unmarshal(raw, &before)
		}
		if raw := current.Models[change.ModelID]; raw != nil {
			_ = json.Unmarshal(raw, &after)
		}
		fields := make([]CatalogFieldChange, 0)
		for key, old := range before {
			if now := after[key]; !equalCatalogJSON(old, now) {
				fields = append(fields, CatalogFieldChange{Field: key, Before: old, After: now})
			}
		}
		for key, now := range after {
			if _, exists := before[key]; !exists {
				fields = append(fields, CatalogFieldChange{Field: key, After: now})
			}
		}
		sort.Slice(fields, func(i, j int) bool { return fields[i].Field < fields[j].Field })
		out = append(out, CatalogModelChange{Kind: kind, ModelID: change.ModelID, Fields: fields})
	}
	return out
}

func sortChanges(changes []Change) {
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].ModelID == changes[j].ModelID {
			return changes[i].Kind < changes[j].Kind
		}
		return changes[i].ModelID < changes[j].ModelID
	})
}
