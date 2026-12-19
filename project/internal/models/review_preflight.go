package models

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

var ErrReviewConflict = errors.New("model review evidence is stale or invalid")

// ReviewPreflightStore provides listing diagnostics and records upstream tests.
// Its diagnostics omit raw catalog JSON, internal pricing and credentials.
type ReviewPreflightStore struct{ repo postgresReviewRepository }

func NewReviewPreflightStore(db reviewQueryer) ReviewPreflightStore {
	if db == nil {
		return ReviewPreflightStore{}
	}
	return ReviewPreflightStore{repo: postgresReviewRepository{pool: db}}
}

func (s ReviewPreflightStore) Available() bool { return s.repo.pool != nil }

type PendingSourceSnapshot struct {
	ID             string    `json:"id"`
	CatalogVersion string    `json:"catalog_version"`
	SHA256         string    `json:"sha256"`
	ModelCount     int       `json:"model_count"`
	OfferingCount  int       `json:"offering_count"`
	FetchedAt      time.Time `json:"fetched_at"`
}

type ModelReviewPreflight struct {
	OfferingID     string   `json:"offering_id"`
	PublicModelID  string   `json:"public_model_id"`
	Status         string   `json:"status"`
	ListedOnly     bool     `json:"listed_only,omitempty"`
	Missing        []string `json:"missing"`
	PriceVersionID string   `json:"price_version_id,omitempty"`
	CapabilityIDs  []string `json:"capability_ids,omitempty"`
	TestIDs        []string `json:"test_ids,omitempty"`
}

// ModelTestImport records a human attestation of an already executed test.
// An existing capability can be referenced, or an initial capability imported alongside the test.
type ModelTestImport struct {
	SourceSnapshotID  string                 `json:"source_snapshot_id"`
	CapabilityID      string                 `json:"capability_id"`
	Capability        *ModelCapabilityImport `json:"capability"`
	TestedAt          time.Time              `json:"tested_at"`
	UpstreamRequestID string                 `json:"upstream_request_id"`
	SourceReference   string                 `json:"source_reference"`
	EvidenceSummary   string                 `json:"evidence_summary"`
	ParametersSummary json.RawMessage        `json:"parameters_summary"`
	UsageReconciled   bool                   `json:"usage_reconciled"`
	ResultVerified    bool                   `json:"result_verified"`
	// References evidence that the capability's four token maxima cover all admitted requests.
	TokenUpperBoundReference string `json:"token_upper_bound_reference,omitempty"`
}

type ModelCapabilityImport struct {
	EndpointType             string          `json:"endpoint_type"`
	RequestSchema            json.RawMessage `json:"request_schema"`
	ResponseSchema           json.RawMessage `json:"response_schema"`
	Constraints              json.RawMessage `json:"constraints_json"`
	ReviewedPublicParameters json.RawMessage `json:"reviewed_public_parameters"`
	ContractPassed           bool            `json:"contract_passed"`
}

type ModelTestEvidence struct {
	CapabilityID string `json:"capability_id"`
	TestID       string `json:"test_id"`
}

func (s ReviewPreflightStore) ImportTest(ctx context.Context, operatorID, offeringID string, input ModelTestImport) (ModelTestEvidence, error) {
	if !s.Available() || !validCatalogUUID(operatorID) || !validCatalogUUID(offeringID) || !input.valid() {
		return ModelTestEvidence{}, ErrCatalogInput
	}
	return s.repo.importTest(ctx, operatorID, offeringID, input)
}

func (in ModelTestImport) valid() bool {
	if !validCatalogUUID(in.SourceSnapshotID) || in.TestedAt.IsZero() || !validPublicText(in.UpstreamRequestID, 200, true) ||
		strings.TrimSpace(in.UpstreamRequestID) != in.UpstreamRequestID || !validPublicText(in.SourceReference, 1024, true) ||
		!validPublicText(in.EvidenceSummary, 4096, true) || !in.UsageReconciled || !in.ResultVerified || !validEvidenceObject(in.ParametersSummary) ||
		!validPublicText(in.TokenUpperBoundReference, 1024, false) || strings.TrimSpace(in.TokenUpperBoundReference) != in.TokenUpperBoundReference {
		return false
	}
	c := in.Capability
	if c == nil {
		return validCatalogUUID(in.CapabilityID)
	}
	return in.CapabilityID == "" && c.ContractPassed && validIdentifier(c.EndpointType, 80) &&
		validEvidenceObject(c.RequestSchema) && validEvidenceObject(c.ResponseSchema) &&
		validEvidenceObject(c.Constraints) && safeReviewedParameters(c.ReviewedPublicParameters)
}

func validEvidenceObject(raw []byte) bool {
	var object map[string]any
	return len(raw) <= 64<<10 && json.Unmarshal(raw, &object) == nil && object != nil &&
		!hasDuplicateJSONKeys(raw) && !containsCredential(object)
}

// Review preflight SQL lives in review_repository.go; this service owns
// validation, authorization policy, and presentation of safe diagnostics.

// ListGaps includes draft and unpublished offerings, unlike the legacy
// published-only audit. A missing migration never yields a misleading checklist.
func (s ReviewPreflightStore) ListGaps(ctx context.Context, operatorID string, now time.Time, limit int) ([]ModelReviewPreflight, error) {
	return s.preflight(ctx, operatorID, "", now, limit)
}

func (s ReviewPreflightStore) Preflight(ctx context.Context, operatorID, offeringID string, now time.Time) (ModelReviewPreflight, error) {
	if !validCatalogUUID(offeringID) {
		return ModelReviewPreflight{}, ErrCatalogInput
	}
	items, err := s.preflight(ctx, operatorID, offeringID, now, 1)
	if err != nil {
		return ModelReviewPreflight{}, err
	}
	if len(items) == 0 {
		return ModelReviewPreflight{}, ErrCatalogNotFound
	}
	return items[0], nil
}

func (s ReviewPreflightStore) preflight(ctx context.Context, operatorID, offeringID string, now time.Time, limit int) ([]ModelReviewPreflight, error) {
	if now.IsZero() || limit < 1 || limit > 100 {
		return nil, ErrCatalogInput
	}
	if !s.Available() || !validCatalogUUID(operatorID) {
		return nil, ErrCatalogInput
	}
	repository := s.repo
	if err := authorizeReviewPreflight(ctx, s.repo.pool, operatorID); err != nil {
		return nil, err
	}
	var id any
	if offeringID != "" {
		id = offeringID
	}
	result, err := repository.preflight(ctx, now, id, limit)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	return result, nil
}

func preflightMissing(published, source, capability, test, price, publishedEvidence bool) []string {
	missing := make([]string, 0, 6)
	if !published {
		missing = append(missing, "publication_state")
	} else if !publishedEvidence {
		missing = append(missing, "publication_evidence")
	}
	for _, check := range []struct {
		ok   bool
		name string
	}{{source, "matching_source_snapshot"}, {capability, "capability_contract"},
		{test, "matching_real_test"}, {price, "active_platform_price"}} {
		if !check.ok {
			missing = append(missing, check.name)
		}
	}
	return missing
}

// Inspect the same public parameter snapshot without projecting its contents
// to the operator checklist. A checked review flag is not proof of safe copy.
func safeReviewedParameters(raw []byte) bool {
	if len(raw) > 64<<10 {
		return false
	}
	var parameters map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if decoder.Decode(&parameters) != nil || len(parameters) == 0 {
		return false
	}
	// Go's normal object decoder silently keeps the last duplicate key. An
	// ambiguous review snapshot must never be reported as publicly safe.
	if hasDuplicateJSONKeys(raw) {
		return false
	}
	copy, err := clonePublicParameters(parameters)
	return err == nil && safePublicParameters(copy)
}

func hasDuplicateJSONKeys(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var parse func() bool
	parse = func() bool {
		tok, err := dec.Token()
		if err != nil {
			return true
		}
		open, ok := tok.(json.Delim)
		if !ok {
			return false
		}
		if open != '{' && open != '[' {
			return true
		}
		keys := make(map[string]bool)
		for dec.More() {
			if open == '{' {
				key, err := dec.Token()
				if err != nil {
					return true
				}
				name, ok := key.(string)
				if !ok || keys[name] {
					return true
				}
				keys[name] = true
			}
			if parse() {
				return true
			}
		}
		_, err = dec.Token()
		return err != nil
	}
	if parse() {
		return true
	}
	_, err := dec.Token()
	return err != io.EOF
}

func (s ReviewPreflightStore) PendingSnapshots(ctx context.Context, operatorID string, limit int) ([]PendingSourceSnapshot, error) {
	if limit < 1 || limit > 100 {
		return nil, ErrCatalogInput
	}
	if !s.Available() || !validCatalogUUID(operatorID) {
		return nil, ErrCatalogInput
	}
	repository := s.repo
	if err := authorizeReviewPreflight(ctx, s.repo.pool, operatorID); err != nil {
		return nil, err
	}
	result, err := repository.pendingSnapshots(ctx, limit)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	return result, nil
}
