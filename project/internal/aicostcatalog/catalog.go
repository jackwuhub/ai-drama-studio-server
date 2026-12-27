// Package aicostcatalog turns AiCost discovery metadata into review candidates.
// It does not establish callability, configure execution, or interpret prices.
package aicostcatalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxPayloadBytes = 2 << 20
	maxModels       = 10000
	maxLabels       = 64
)

var (
	ErrCatalog    = errors.New("invalid AiCost distributor catalog")
	ErrVisibility = errors.New("invalid AiCost model visibility list")
)

// Catalog retains only the fields needed for reviewing a candidate.
type Catalog struct {
	Models map[string]Metadata `json:"models"`
}

type Metadata struct {
	OriginalType   string   `json:"original_type,omitempty"`
	EndpointLabels []string `json:"endpoint_labels,omitempty"`
	VideoUnit      string   `json:"video_unit,omitempty"`
}

type Candidate struct {
	ModelID string `json:"model_id"`
	Kind    Kind   `json:"kind"`
	Metadata
	Evidence []Evidence `json:"evidence"`
	Reasons  []Reason   `json:"reasons"`
}

// Parse rejects malformed or ambiguous distributor records rather than choosing
// an arbitrary duplicate or making a failed refresh look like missing models.
// Price, group, description, parameter, and request fields are not retained.
func Parse(raw []byte) (Catalog, error) {
	if len(raw) == 0 || len(raw) > maxPayloadBytes || !utf8.Valid(raw) || !json.Valid(raw) {
		return Catalog{}, ErrCatalog
	}
	root, err := decodeObject(raw)
	if err != nil || string(bytes.TrimSpace(root["success"])) != "true" {
		return Catalog{}, ErrCatalog
	}
	data, err := decodeObject(root["data"])
	if err != nil {
		return Catalog{}, ErrCatalog
	}
	var rows []json.RawMessage
	if json.Unmarshal(data["models"], &rows) != nil || rows == nil || len(rows) > maxModels {
		return Catalog{}, ErrCatalog
	}
	result := Catalog{Models: make(map[string]Metadata, len(rows))}
	for i, row := range rows {
		id, m, ok := parseRow(row)
		if !ok {
			return Catalog{}, fmt.Errorf("%w: malformed model at row %d", ErrCatalog, i+1)
		}
		if _, exists := result.Models[id]; exists {
			return Catalog{}, fmt.Errorf("%w: duplicate model at row %d", ErrCatalog, i+1)
		}
		result.Models[id] = m
	}
	return result, nil
}

func parseRow(raw []byte) (string, Metadata, bool) {
	row, err := decodeObject(raw)
	if err != nil {
		return "", Metadata{}, false
	}
	var id string
	if json.Unmarshal(row["model_name"], &id) != nil || !validID(id) {
		return "", Metadata{}, false
	}
	typ, okType := optionalAtom(row["model_type"])
	unit, okUnit := optionalAtom(row["video_billing_unit"])
	if !okType || !okUnit {
		return "", Metadata{}, false
	}
	var labels []string
	if value, ok := row["supported_endpoint_types"]; ok {
		var rawLabels []json.RawMessage
		if json.Unmarshal(value, &rawLabels) != nil || len(rawLabels) > maxLabels {
			return "", Metadata{}, false
		}
		for _, label := range rawLabels {
			s, ok := optionalAtom(label)
			if !ok || s == "" {
				return "", Metadata{}, false
			}
			labels = append(labels, s)
		}
		slices.Sort(labels)
		labels = slices.Compact(labels)
	}
	return id, Metadata{OriginalType: typ, EndpointLabels: labels, VideoUnit: unit}, true
}

// decodeObject checks exact JSON keys and rejects duplicate properties at the
// protocol levels we consume. The contents of ignored values remain opaque.
func decodeObject(raw []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return nil, ErrCatalog
	}
	out := map[string]json.RawMessage{}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return nil, ErrCatalog
		}
		if _, exists := out[key]; exists {
			return nil, ErrCatalog
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, ErrCatalog
		}
		out[key] = value
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return nil, ErrCatalog
	}
	return out, nil
}

// Optional null/absent fields are missing evidence, not a category hint. Keep
// the original spelling of enum-like metadata; do not retain arbitrary prose.
func optionalAtom(raw []byte) (string, bool) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", true
	}
	var s string
	if json.Unmarshal(raw, &s) != nil || len(s) > 64 {
		return "", false
	}
	for i, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			i > 0 && strings.ContainsRune("_.-", r) {
			continue
		}
		return "", false
	}
	return s, true
}

func validID(id string) bool {
	if id == "" || len(id) > 200 {
		return false
	}
	for _, r := range id {
		if r == utf8.RuneError || unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// Build returns exactly one candidate per visible ID, sorted by exact ID.
// A visible ID missing from the catalog is always unknown, even if its name
// matches a documented family. Distributor-only IDs are never returned.
func Build(visibleIDs []string, raw []byte) ([]Candidate, error) {
	if len(visibleIDs) > maxModels {
		return nil, ErrVisibility
	}
	seen := make(map[string]struct{}, len(visibleIDs))
	for i, id := range visibleIDs {
		_, duplicate := seen[id]
		if !validID(id) || duplicate {
			return nil, fmt.Errorf("%w: invalid or duplicate model at position %d", ErrVisibility, i+1)
		}
		seen[id] = struct{}{}
	}
	catalog, err := Parse(raw)
	if err != nil {
		return nil, err
	}
	ids := slices.Clone(visibleIDs)
	slices.Sort(ids)
	out := make([]Candidate, 0, len(ids))
	for _, id := range ids {
		m, exists := catalog.Models[id]
		out = append(out, classify(id, m, exists))
	}
	return out, nil
}
