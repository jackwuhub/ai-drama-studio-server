package models

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ai-drama-studio-server/internal/modelicon"
	"ai-drama-studio-server/internal/pricing"
)

// ErrReviewUnavailable indicates that current listing evidence is missing or stale.
var ErrReviewUnavailable = errors.New("model publication review is not persisted")
var ErrPublicModelUnavailable = errors.New("one or more models are not publicly approved")
var ErrPublicModelNotFound = errors.New("public model not found")

// PublicStore serves the reviewed model catalog and creates user quotes.
type PublicStore struct{ repo readRepository }

func NewPublicStore(pool publicReadDB) PublicStore {
	if pool == nil {
		return PublicStore{}
	}
	return PublicStore{repo: readRepository{db: pool}}
}

// XiaoxiaoOnly hides removed-provider offerings during the test database reset.
func (s PublicStore) XiaoxiaoOnly() PublicStore {
	s.repo.xiaoxiaoOnly = true
	return s
}

func (s PublicStore) Available() bool { return s.repo.db != nil }

// ReviewPreflight returns an operator diagnostics store for the same database
// dependency without making the HTTP transport construct storage adapters.
func (s PublicStore) ReviewPreflight() ReviewPreflightStore {
	return NewReviewPreflightStore(s.repo.db)
}

// Only the most recent decision may authorize a publication. All conditions
// are checked against CURRENT configuration, not merely the state at the time
// the publication trigger ran. The test evidence must itself identify the
// actual credential scope and model and attest reconciliation and result
// verification: review flags alone cannot establish that a real call ran.
// Any newer test, including a failed one, invalidates the reviewed test.
const publicModelColumns = `SELECT o.id::text, public.offering_legacy_model_key(o.id) AS public_model_id, o.display_name,
    COALESCE(o.public_description,''), o.capability,
    r.reviewed_public_parameters, p.billing_unit,
    r.public_price_rule->>'rule', r.max_points::text`
const publicModelOrder = ` ORDER BY o.id`
const publicModelsQuery = publicModelColumns + publicModelEligibility + publicModelOrder

const publicModelEligibility = `
FROM public.model_offerings o
JOIN LATERAL (
    SELECT r.* FROM public.model_publication_reviews r
    WHERE r.offering_id=o.id ORDER BY r.reviewed_at DESC, r.id DESC LIMIT 1
) r ON r.decision='approved'
JOIN public.model_capabilities c ON c.id=r.capability_id AND c.offering_id=o.id
JOIN public.model_tests t ON t.id=r.test_id AND t.offering_id=o.id
JOIN public.price_versions p ON p.id=r.price_version_id AND p.offering_id=o.id
JOIN public.model_source_receipts s ON s.id=r.source_snapshot_id
WHERE o.status='published' AND o.published_at IS NOT NULL AND o.published_at <= $1
	AND NOT EXISTS (SELECT 1 FROM public.model_capabilities other_c
		WHERE other_c.offering_id=o.id AND other_c.id<>r.capability_id)
    AND o.upstream_snapshot_id=r.source_snapshot_id
    AND s.fetch_status='succeeded' AND s.source_scope=r.credential_scope
    AND o.upstream_model_id=r.upstream_model_id
    AND o.display_name=r.reviewed_display_name
    AND o.public_description IS NOT DISTINCT FROM r.reviewed_public_description
    AND (o.id::text=r.reviewed_public_model_id OR public.offering_legacy_model_key(o.id)=r.reviewed_public_model_id)
    AND o.capability=r.reviewed_capability
    AND r.source_reviewed AND r.public_copy_reviewed AND r.upstream_visible
    AND r.adapter_reviewed AND r.contract_passed
    AND r.usage_reconciled AND r.result_verified
    AND r.conversion_verified AND r.upper_bound_verified AND r.price_public_copy_reviewed
    AND btrim(r.evidence_summary) <> ''
    AND c.test_status='passed' AND c.tested_at IS NOT NULL
    AND c.endpoint_type=r.reviewed_endpoint_type
    AND c.request_schema=r.reviewed_request_schema
    AND c.response_schema=r.reviewed_response_schema
    AND c.constraints_json=r.reviewed_constraints
    AND t.endpoint_type=c.endpoint_type AND t.test_status='passed'
    AND t.tested_at >= c.tested_at
    AND nullif(btrim(t.upstream_request_id),'') IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM public.model_tests newer_test
        WHERE newer_test.offering_id=o.id AND newer_test.endpoint_type=c.endpoint_type
          AND (newer_test.tested_at, newer_test.id) > (t.tested_at, t.id))
    AND r.test_credential_scope=r.credential_scope
    AND r.test_upstream_model_id=o.upstream_model_id
    AND t.evidence->>'credential_scope'=r.credential_scope
    AND t.evidence->>'upstream_model_id'=o.upstream_model_id
    AND t.evidence->>'usage_reconciled'='true'
    AND t.evidence->>'result_verified'='true'
    AND p.pricing_rule=r.reviewed_pricing_rule
    AND p.billing_unit IN ('token','request','image','second','tiered')
    AND p.billing_unit=r.reviewed_billing_unit
    AND p.effective_at <= $1 AND (p.retired_at IS NULL OR p.retired_at > $1)
    AND NOT EXISTS (SELECT 1 FROM public.price_versions newer
        WHERE newer.offering_id=o.id AND newer.id<>p.id
          AND newer.effective_at <= $1 AND (newer.retired_at IS NULL OR newer.retired_at > $1)
          AND (newer.effective_at, newer.version_no) >= (p.effective_at, p.version_no))
    AND jsonb_typeof(r.reviewed_public_parameters)='object'
    AND r.reviewed_public_parameters <> '{}'::jsonb
    AND jsonb_typeof(r.public_price_rule)='object'
	AND NOT EXISTS (SELECT 1 FROM jsonb_object_keys(r.public_price_rule) AS keys(key) WHERE keys.key <> 'rule')
    AND nullif(btrim(r.public_price_rule->>'rule'),'') IS NOT NULL
    AND r.max_points IS NOT NULL AND r.max_points >= 0`

// ListPublic returns an empty result and ErrReviewUnavailable on legacy
// installations. The caller authenticates the Key; its whitelist is keyed by
// offering UUID, never by the public model name or upstream model identifier.
func (s PublicStore) ListPublic(ctx context.Context, keyID string, allowedOfferingIDs map[string]bool, now time.Time) ([]PublicModel, error) {
	return s.readPublic(ctx, keyID, allowedOfferingIDs, now, "", "", false)
}

// FindPublic allows an explicit lookup of an existing alias (including for
// previously whitelisted Keys) without putting aliases in model discovery.
func (s PublicStore) FindPublic(ctx context.Context, keyID string, allowedOfferingIDs map[string]bool, now time.Time, id string) (PublicModel, error) {
	if !validIdentifier(id, 160) {
		return PublicModel{}, ErrPublicModelNotFound
	}
	return s.findPublic(ctx, keyID, allowedOfferingIDs, now, legacyPublicModelIDFilter, id)
}

// FindPublicByOffering verifies the same publication and Key eligibility as
// public discovery, but selects an exact offering and permits legacy aliases.
// An offering ID must come from a trusted lookup, not directly from a public
// model field.
func (s PublicStore) FindPublicByOffering(ctx context.Context, keyID string, allowedOfferingIDs map[string]bool, now time.Time, offeringID string) (PublicModel, error) {
	if !validCatalogUUID(offeringID) {
		return PublicModel{}, ErrPublicModelNotFound
	}
	offeringID = strings.ToLower(offeringID)
	if keyID != "" && !allowedOfferingIDs[offeringID] {
		return PublicModel{}, ErrPublicModelNotFound
	}
	return s.findPublic(ctx, keyID, allowedOfferingIDs, now, publicOfferingIDFilter, offeringID)
}

// FindPublicByCallName resolves an exact registered name to its offering
// inside the eligibility statement, with legacy fallback only before 072.
func (s PublicStore) FindPublicByCallName(ctx context.Context, keyID string, allowedOfferingIDs map[string]bool, now time.Time, name string) (PublicModel, error) {
	if !validIdentifier(name, 160) {
		return PublicModel{}, ErrPublicModelNotFound
	}
	if !s.Available() {
		return PublicModel{}, ErrReviewUnavailable
	}
	available, err := s.repo.offeringCallNamesAvailable(ctx)
	if err != nil {
		return PublicModel{}, ErrCatalogStorage
	}
	if available {
		return s.findPublic(ctx, keyID, allowedOfferingIDs, now, publicCallNameFilter, name)
	}
	internalID, err := s.ResolveCallName(ctx, name)
	if err != nil {
		return PublicModel{}, err
	}
	return s.FindPublic(ctx, keyID, allowedOfferingIDs, now, internalID)
}

func (s PublicStore) findPublic(ctx context.Context, keyID string, allowedOfferingIDs map[string]bool, now time.Time, filter, input string) (PublicModel, error) {
	items, err := s.readPublic(ctx, keyID, allowedOfferingIDs, now, filter, input, true)
	if err != nil {
		return PublicModel{}, err
	}
	if len(items) == 0 {
		return PublicModel{}, ErrPublicModelNotFound
	}
	return items[0], nil
}

func (s PublicStore) readPublic(ctx context.Context, keyID string, allowedOfferingIDs map[string]bool, now time.Time, filter, input string, explicit bool) ([]PublicModel, error) {
	return s.readPublicProjection(ctx, keyID, allowedOfferingIDs, now, filter, input, explicit, nil)
}

func (s PublicStore) readPublicProjection(ctx context.Context, keyID string, allowedOfferingIDs map[string]bool, now time.Time, filter, input string, explicit bool, decorate func(*PublicModel, publicModelRow)) ([]PublicModel, error) {
	result := make([]PublicModel, 0)
	if !s.Available() {
		return result, ErrReviewUnavailable
	}
	if now.IsZero() {
		return result, ErrCatalogInput
	}
	repository := s.repo
	available, err := repository.publicReviewAvailable(ctx)
	if err != nil {
		return result, ErrCatalogStorage
	}
	if !available {
		return result, ErrReviewUnavailable
	}
	if keyID != "" && len(allowedOfferingIDs) == 0 {
		return result, nil
	}
	rows, err := repository.listPublic(ctx, now, filter, input)
	if err != nil {
		return result, ErrCatalogStorage
	}
	for _, row := range rows {
		if (!explicit && row.legacyAlias) || (filter == legacyPublicModelIDFilter && row.modelID != input) ||
			(filter == publicOfferingIDFilter && row.offeringID != input) {
			continue
		}
		if keyID != "" && !allowedOfferingIDs[row.offeringID] {
			continue
		}
		item, ok := reviewedPublicModelWithUpscale(row.offeringID, row.modelID, row.name, row.description, row.capability,
			row.rawParameters, row.unit, row.rule, row.maxPoints, resolvedPublicUpscale(row.upstreamModel, row.constraints))
		if ok {
			if row.publicOverride != nil {
				item.Description = ""
				if description, safe := operatorPublicDescription(*row.publicOverride); safe {
					item.Description = description
				}
			}
			item.API = publishedAPICapabilities(item.Capability, row.upstreamModel, row.constraints)
			if publicationOnly(row.constraints) {
				item.Price.MaxPoints = "" // there is no executable reservation ceiling
			}
			upscale := len(item.Modes) == 1 && item.Modes[0] == videoUpscaleMode
			if upscale {
				if len(item.API) != 1 || item.API[0].Mode != videoUpscaleMode {
					continue
				}
			} else if xiaoxiaoStatementConstraints(row.constraints) {
				item.Price = publicStatementCatalogPrice(item.Price, row)
			} else {
				item.Price = publicCatalogPrice(item.Price, row.priceVersionRule)
			}
			if !upscale && row.capability == "video_generation" && row.unit == string(pricing.Second) {
				if c, err := parseQuoteContract(row.constraints, row.offeringID, pricing.Second, row.maxPoints); err == nil && c.RequestSeconds {
					item.Price.MaxPoints = "" // internal accounting ceiling is not a model-wide quote
				}
			}
			projectPublicCapabilities(&item, row.constraints, upscale)
			if item.Capability == "text" && item.Price.Unit == string(pricing.Tiered) && len(item.API) > 0 {
				item.Price.TieredEstimate = publicTieredPriceEstimate(row)
				if item.Price.TieredEstimate != nil {
					item.Price.Rule = "按实际用量结算；以下为短上下文参考估算"
				}
			}
			item.Icon = modelicon.ForModel(row.icon, row.upstreamModel)
			item.MetricsModelID = row.upstreamModel
			item.PublishedAt = row.publishedAt.UTC()
			if decorate != nil {
				decorate(&item, row)
			}
			result = append(result, item)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].ID == result[j].ID {
			return result[i].Capability < result[j].Capability
		}
		return result[i].ID < result[j].ID
	})
	return result, nil
}

// DetailPublic returns only the current independently reviewed projection.
// Unknown, withdrawn and unreviewed public identifiers have the same result.
func (s PublicStore) DetailPublic(ctx context.Context, publicID string, now time.Time) (PublicModel, error) {
	return s.FindPublic(ctx, "", nil, now, publicID)
}

// ValidatePublicModelIDs checks operator Skill applicability against the same
// approved public projection exposed to users. An unavailable publication
// review schema remains an error so callers can fail closed before persisting
// stale or fabricated model names.
func (s PublicStore) ValidatePublicModelIDs(ctx context.Context, modelIDs []string, now time.Time) error {
	if len(modelIDs) == 0 {
		return nil
	}
	available, err := s.ListPublic(ctx, "", nil, now)
	if err != nil {
		return err
	}
	approved := make(map[string]bool, len(available))
	for _, item := range available {
		approved[item.ID] = true
	}
	for _, modelID := range modelIDs {
		if !approved[modelID] {
			return ErrPublicModelUnavailable
		}
	}
	return nil
}

func reviewedPublicModel(offeringID, id, name, description, capability string, rawParameters []byte, unit, rule, maxPoints string) (PublicModel, bool) {
	return reviewedPublicModelWithUpscale(offeringID, id, name, description, capability, rawParameters, unit, rule, maxPoints, VideoUpscaleResolution(id))
}

// UUID-backed offerings cannot convey protocol affinity. Check the raw model
// against the fixed resolution derived from the published execution contract.
func resolvedPublicUpscale(upstreamModel string, constraints []byte) string {
	resolution := VideoUpscaleResolution(upstreamModel)
	if resolution == "" || publicationOnly(constraints) {
		return ""
	}
	var contract struct {
		Resolution string `json:"video_upscale"`
	}
	if json.Unmarshal(constraints, &contract) == nil && contract.Resolution == resolution {
		return resolution
	}
	return ""
}

func reviewedPublicModelWithUpscale(offeringID, id, name, description, capability string, rawParameters []byte, unit, rule, maxPoints, resolution string) (PublicModel, bool) {
	var params map[string]any
	if !validPublicText(name, 256, true) || (unit != "tiered" && !validPublicText(rule, 4096, true)) {
		return PublicModel{}, false
	}
	name, description = publicCatalogCopy(name, description)
	if !validPublicText(description, 4096, false) {
		// Optional presentation text must never withdraw an executable model.
		description = ""
	}
	price := publicPriceProjection(unit, rule, maxPoints)
	if !validCatalogUUID(offeringID) || !validIdentifier(id, 160) || !validPublicCopy(name, description, price.Rule) || !validCapability(capability) ||
		!validBillingUnit(unit) || len(rawParameters) > 64<<10 ||
		json.Unmarshal(rawParameters, &params) != nil || hasDuplicateJSONKeys(rawParameters) {
		return PublicModel{}, false
	}
	// Reviewed Second contracts require a numeric cap. An exact upscale with
	// its generated public mode and fixed resolution is the sole exception;
	// the existing SQL gate also requires current activation provenance.
	upscale := resolution != "" && capability == "video_generation" && unit == string(pricing.Second) &&
		rule == videoUpscalePublicRule && price.MaxPoints == "" && params["mode"] == videoUpscaleMode && params["resolution"] == resolution
	postpay := unit == "tiered" || unit == "token" || upscale
	if !(postpay && price.MaxPoints == "") && !validPoints(price.MaxPoints) {
		return PublicModel{}, false
	}
	params, err := clonePublicParameters(params)
	if err != nil || !safePublicParameters(params) {
		return PublicModel{}, false
	}
	modes := PublicModes(capability, params["reference_image"] == true)
	if upscale {
		modes = []string{videoUpscaleMode}
	}
	return PublicModel{ID: id, OfferingID: offeringID, Name: name, Description: description, Capability: capability,
		Modes: modes, Parameters: publicCatalogParameters(params), Price: price}, true
}

// Public copy is reviewed but still untrusted. Bound both persisted and
// in-memory projections, and reject obvious URLs/credentials even when they
// are hidden in an otherwise innocuous parameter value.
var publicSecretPattern = regexp.MustCompile(`(?i)\bbearer\b|ads_sk_|\bsk-[a-z0-9_-]+`)

func validPublicText(s string, maxBytes int, required bool) bool {
	if len(s) > maxBytes || !utf8.ValidString(s) || (required && strings.TrimSpace(s) == "") {
		return false
	}
	lower := strings.ToLower(s)
	if strings.Contains(lower, "http://") || strings.Contains(lower, "https://") || publicSecretPattern.MatchString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validPublicCopy(name, description, rule string) bool {
	return validPublicText(name, 256, true) && validPublicText(description, 4096, false) && validPublicText(rule, 4096, true)
}

func safePublicParameters(parameters map[string]any) bool {
	return len(parameters) != 0 && safePublicValue(parameters, 0)
}

const maxPublicParameterDepth = 16

func safePublicValue(value any, depth int) bool {
	if depth > maxPublicParameterDepth {
		return false
	}
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			if !validPublicText(key, 256, false) || containsInternalPublicField(map[string]any{key: nil}) || !safePublicValue(item, depth+1) {
				return false
			}
		}
	case []any:
		for _, item := range v {
			if !safePublicValue(item, depth+1) {
				return false
			}
		}
	case string:
		return validPublicText(v, 4096, false)
	case nil, bool, float64:
		return true
	default:
		return false
	}
	return true
}

// A reviewed JSON document is not automatically safe to expose. Block even
// nested upstream/cost/scope fields if a review accidentally included one.
func containsInternalPublicField(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			name := strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(key))
			for _, forbidden := range []string{"upstream", "scope", "cost", "raw", "payload", "evidence", "pricingrule", "secret", "credential"} {
				if strings.Contains(name, forbidden) {
					return true
				}
			}
			if containsInternalPublicField(item) {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if containsInternalPublicField(item) {
				return true
			}
		}
	}
	return false
}

// ReviewGap is operator-only diagnostic metadata, never a public response.
// No upstream identifier, credential scope, cost, or raw JSON is selected.
type ReviewGap struct {
	OfferingID    string   `json:"offering_id"`
	PublicModelID string   `json:"public_model_id"`
	Missing       []string `json:"missing"`
}

// These are absent from migration 000001, not inferred from a JSON document,
// status value, or the presence of a related row. Explicit columns (or another
// auditable review record) and corresponding writes are required before any
// public listing can be enabled.
var missingReviewFields = []string{
	"source_reviewed", "public_copy_reviewed", "upstream_visible", "credential_scope",
	"adapter_reviewed", "contract_passed", "reviewed_public_parameters",
	"test_credential_scope", "test_upstream_model_id", "usage_reconciled", "result_verified",
	"public_price_rule", "max_points", "conversion_verified", "upper_bound_verified", "price_public_copy_reviewed",
}

// Only already-published rows are inspected. This query checks the strongest
// evidence available in the CURRENT migration, including a matching endpoint,
// nonempty upstream request ID and test no older than the capability. These
// checks are necessary, but not sufficient, to publish: the audit always lists
// the unpersisted review fields as missing, even when every SQL check passes.
const publishedReviewQuery = `SELECT o.id::text, public.offering_legacy_model_key(o.id),
    o.upstream_snapshot_id IS NOT NULL AND EXISTS (
        SELECT 1 FROM public.model_source_receipts s
        WHERE s.id=o.upstream_snapshot_id AND s.fetch_status='succeeded'),
    o.published_at IS NOT NULL AND o.published_at <= $1,
    EXISTS (SELECT 1 FROM public.model_capabilities c WHERE c.offering_id=o.id),
    NOT EXISTS (SELECT 1 FROM public.model_capabilities c
        WHERE c.offering_id=o.id AND (c.test_status <> 'passed' OR c.tested_at IS NULL)),
    NOT EXISTS (SELECT 1 FROM public.model_capabilities c
        WHERE c.offering_id=o.id AND NOT EXISTS (
            SELECT 1 FROM public.model_tests t WHERE t.offering_id=o.id
                AND t.endpoint_type=c.endpoint_type AND t.test_status='passed'
                AND t.upstream_request_id IS NOT NULL AND btrim(t.upstream_request_id) <> ''
                AND t.tested_at >= c.tested_at)),
    EXISTS (SELECT 1 FROM public.price_versions p WHERE p.offering_id=o.id
        AND p.effective_at <= $1 AND (p.retired_at IS NULL OR p.retired_at > $1))
FROM public.model_offerings o
WHERE o.status='published'
 ORDER BY o.id LIMIT $2`

// ListPublishedReviewGaps is a read-only operator checklist. The caller must
// supply an authenticated operator UUID; this method verifies the active
// operator in the DB. Never route it to a user or platform Key.
func (s PublicStore) ListPublishedReviewGaps(ctx context.Context, operatorID string, now time.Time, limit int) ([]ReviewGap, error) {
	repo := s.repo
	if !s.Available() || !validCatalogUUID(operatorID) || now.IsZero() || limit < 1 || limit > 100 {
		return nil, ErrCatalogInput
	}
	active, err := s.repo.activeOperator(ctx, operatorID)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	if !active {
		return nil, ErrCatalogForbidden
	}
	available, err := repo.reviewMigrationAvailable(ctx)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	if !available {
		return nil, ErrReviewUnavailable
	}
	results, err := repo.listPublishedReviewGaps(ctx, now, limit)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	return results, nil
}

func reviewMissing(snapshot, published, capability, passed, evidence, price bool) []string {
	missing := make([]string, 0, len(missingReviewFields)+6)
	if !snapshot {
		missing = append(missing, "source_snapshot")
	}
	if !published {
		missing = append(missing, "publication_time")
	}
	if !capability {
		missing = append(missing, "capability_missing")
	} else {
		if !passed {
			missing = append(missing, "capability_test_status")
		}
		if !evidence {
			missing = append(missing, "matching_test_evidence")
		}
	}
	if !price {
		missing = append(missing, "active_price")
	}
	return append(missing, missingReviewFields...)
}
