package models

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"regexp"
	"slices"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
)

const (
	draftImageModel      = "gpt-image-2"
	draftImageCapability = "image_generation"
	draftImageGroup      = "gpt-image-2-主"
	draftImageReference  = "aicost-primary-fixed-image-pilot-v1"
)

var draftImageRequestID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// DraftImagePilotSettings is the server's single-image probe, not an input type.
type DraftImagePilotSettings struct {
	Prompt       string `json:"prompt"`
	N            int    `json:"n"`
	Size         string `json:"size"`
	Quality      string `json:"quality"`
	OutputFormat string `json:"output_format"`
	Moderation   string `json:"moderation"`
}

func fixedDraftImageSettings() DraftImagePilotSettings {
	return DraftImagePilotSettings{
		Prompt: "A tiny paper lighthouse on a floating island, illustrated in a whimsical watercolor style.",
		N:      1, Size: "3072x1728", Quality: "auto", OutputFormat: "jpeg", Moderation: "auto",
	}
}

// DraftImagePilotPlan is internal to the operator pilot. It is not a public
// generation contract or a transport DTO; it contains the internal price/scope.
type DraftImagePilotPlan struct {
	OfferingID, PublicModelID, UpstreamModelID, SourceSnapshotID, PriceVersionID string
	CredentialScope, Group                                                       string
	QuotaPerUSD                                                                  uint64
	Pricing                                                                      AICostUSDPricing
	Settings                                                                     DraftImagePilotSettings
	configurationDigest                                                          string
	loadedAt                                                                     time.Time
	capabilityID                                                                 string
}

// ConfigurationDigest binds a reservation to the exact candidate contract and
// effective price. An unrelated catalog sync does not change it.
func (p DraftImagePilotPlan) ConfigurationDigest() string { return p.configurationDigest }

// DraftImagePilotProof is a server-side result assertion. The calling service
// must independently validate the inline result and same-request ledger before
// setting either flag. This type must not be decoded from an HTTP request.
type DraftImagePilotProof struct {
	RequestID      string
	AttemptKey     string
	TestedAt       time.Time
	LedgerVerified bool
	ResultVerified bool
}

// LoadDraftImagePilot reads a candidate for the narrow operator-only pilot.
// It does not admit the model to a public catalog, quote, or generation route.
func (s ReviewPreflightStore) LoadDraftImagePilot(ctx context.Context, operatorID, offeringID string) (DraftImagePilotPlan, error) {
	if !s.Available() || !validCatalogUUID(operatorID) || !validCatalogUUID(offeringID) {
		return DraftImagePilotPlan{}, ErrCatalogInput
	}
	if err := authorizeReviewPreflight(ctx, s.repo.pool, operatorID); err != nil {
		return DraftImagePilotPlan{}, err
	}
	return readDraftImagePilot(ctx, s.repo.pool, offeringID)
}

// ImportDraftImagePilot writes capability and evidence atomically. It takes the
// same offering lock as price saves and publication, then re-reads the plan.
// Neither successful import nor failure updates the offering or its price.
func (s ReviewPreflightStore) ImportDraftImagePilot(ctx context.Context, operatorID string, plan DraftImagePilotPlan, proof DraftImagePilotProof) (ModelTestEvidence, error) {
	if !s.Available() || !validCatalogUUID(operatorID) || !validCatalogUUID(plan.OfferingID) ||
		plan.configurationDigest == "" || !draftImageRequestID.MatchString(proof.RequestID) || !validPublicText(proof.RequestID, 128, true) ||
		proof.TestedAt.IsZero() || !proof.LedgerVerified || !proof.ResultVerified {
		return ModelTestEvidence{}, ErrCatalogInput
	}
	tx, err := s.repo.beginWrite(ctx, operatorID, plan.OfferingID)
	if err != nil {
		return ModelTestEvidence{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))

	// Serializes the latest-source comparison with catalog sync, in the same
	// lock order (offering, then primary catalog) as SaveOperatorPriceDraft.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('aicost-catalog:' || $1, 0))`, AICostPrimaryScope); err != nil {
		return ModelTestEvidence{}, reviewWriteError(err)
	}
	current, err := readDraftImagePilot(ctx, tx, plan.OfferingID)
	if err != nil {
		return ModelTestEvidence{}, err
	}
	if current.configurationDigest != plan.configurationDigest || current.Settings != plan.Settings ||
		current.SourceSnapshotID != plan.SourceSnapshotID || current.PriceVersionID != plan.PriceVersionID ||
		current.PublicModelID != plan.PublicModelID || current.UpstreamModelID != plan.UpstreamModelID ||
		current.CredentialScope != plan.CredentialScope || current.Group != plan.Group || current.QuotaPerUSD != plan.QuotaPerUSD ||
		proof.TestedAt.Before(plan.loadedAt) || proof.TestedAt.After(current.loadedAt) {
		return ModelTestEvidence{}, ErrReviewConflict
	}

	input := ModelTestImport{CapabilityID: current.capabilityID, TestedAt: proof.TestedAt}
	if input.CapabilityID == "" {
		input.Capability = draftImageReviewCapability(current.Group, current.QuotaPerUSD)
	}
	capabilityID, endpoint, err := importReviewCapability(ctx, tx, operatorID, current.OfferingID, input)
	if err != nil {
		return ModelTestEvidence{}, reviewWriteError(err)
	}
	if endpoint != draftImageCapability {
		return ModelTestEvidence{}, ErrReviewConflict
	}
	testID, err := catalogUUID()
	if err != nil {
		return ModelTestEvidence{}, ErrCatalogStorage
	}
	parameters, _ := json.Marshal(draftImageParameters(current.Settings))
	var result ModelTestEvidence
	err = tx.QueryRow(ctx, insertDraftImagePilotEvidence, testID, current.OfferingID, endpoint, parameters,
		proof.RequestID, current.CredentialScope, current.UpstreamModelID, current.SourceSnapshotID,
		current.PriceVersionID, draftImageReference, operatorID, proof.TestedAt, current.Group).
		Scan(&result.TestID)
	if err != nil {
		return ModelTestEvidence{}, reviewWriteError(err)
	}
	if proof.AttemptKey != "" {
		// The HTTP receipt and evidence commit together. A lost response cannot
		// leave a verified test behind with an indeterminate attempt record.
		tag, err := tx.Exec(ctx, `UPDATE public.draft_image_probe_attempts
			SET status='verified',request_id=$5,test_id=$6,updated_at=clock_timestamp()
			WHERE offering_id=$1 AND price_version_id=$2 AND operator_id=$3 AND attempt_key=$4 AND status='running' AND request_id=$5`,
			current.OfferingID, current.PriceVersionID, operatorID, proof.AttemptKey, proof.RequestID, result.TestID)
		if err != nil {
			return ModelTestEvidence{}, reviewWriteError(err)
		}
		if tag.RowsAffected() != 1 {
			return ModelTestEvidence{}, ErrReviewConflict
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return ModelTestEvidence{}, reviewWriteError(err)
	}
	result.CapabilityID = capabilityID
	return result, nil
}

// Query only the offering's pinned primary source and current effective price.
// A newer primary snapshot is fine only if its exact model spec is unchanged.
// The model must be unique within both snapshots. Reject a version in the
// retirement grace period rather than dispatching against a pending change.
const readDraftImagePilotQuery = `SELECT o.id::text,public.offering_legacy_model_key(o.id),o.upstream_model_id,s.id::text,
    p.id::text,s.source_scope,COALESCE(s.catalog_version,''),p.pricing_rule,p.upstream_reference,
    pinned.model,COALESCE(c.id::text,''),c.request_schema,c.response_schema,c.constraints_json,
    COALESCE(c.endpoint_type='image_generation' AND c.test_status='passed' AND c.tested_at<=statement_timestamp(),false),
    NOT EXISTS(SELECT 1 FROM public.model_capabilities other WHERE other.offering_id=o.id AND other.id<>c.id),
    statement_timestamp()
FROM public.model_offerings o
JOIN public.upstream_catalog_snapshots s ON s.id=o.upstream_snapshot_id AND s.fetch_status='succeeded' AND s.source_scope=$2
JOIN LATERAL (SELECT model FROM jsonb_array_elements(CASE WHEN jsonb_typeof(s.payload #> '{data,models}')='array'
    THEN s.payload #> '{data,models}' ELSE '[]'::jsonb END) AS entry(model)
    WHERE model->>'model_name'=o.upstream_model_id) pinned ON true
JOIN LATERAL (SELECT id,payload FROM public.upstream_catalog_snapshots WHERE source_scope=$2 AND fetch_status='succeeded'
     AND catalog_version IS DISTINCT FROM '` + ManualCatalogVersion + `'
    ORDER BY fetched_at DESC,id DESC LIMIT 1) latest ON true
JOIN LATERAL (SELECT model FROM jsonb_array_elements(CASE WHEN jsonb_typeof(latest.payload #> '{data,models}')='array'
    THEN latest.payload #> '{data,models}' ELSE '[]'::jsonb END) AS entry(model)
    WHERE model->>'model_name'=o.upstream_model_id) current_spec ON current_spec.model=pinned.model
JOIN LATERAL (SELECT id,billing_unit,retired_at,pricing_rule,upstream_reference FROM public.price_versions
    WHERE offering_id=o.id AND effective_at<=statement_timestamp() AND (retired_at IS NULL OR retired_at>statement_timestamp())
    ORDER BY effective_at DESC,version_no DESC LIMIT 1) p ON p.billing_unit='request' AND p.retired_at IS NULL
LEFT JOIN LATERAL (SELECT id,endpoint_type,test_status,tested_at,request_schema,response_schema,constraints_json
    FROM public.model_capabilities WHERE offering_id=o.id ORDER BY id LIMIT 1) c ON true
 WHERE o.id=$1 AND o.status IN ('draft','unpublished') AND (o.id=public.offering_id_for_legacy_model_key($4) OR public.offering_legacy_model_key(o.id)=o.id::text)
     AND o.upstream_model_id=$3 AND o.capability='image_generation'
    AND p.upstream_reference->'upstream_spec'=pinned.model
    AND 1=(SELECT count(*) FROM jsonb_array_elements(CASE WHEN jsonb_typeof(s.payload #> '{data,models}')='array'
        THEN s.payload #> '{data,models}' ELSE '[]'::jsonb END) AS entry(model) WHERE model->>'model_name'=$3)
    AND 1=(SELECT count(*) FROM jsonb_array_elements(CASE WHEN jsonb_typeof(latest.payload #> '{data,models}')='array'
        THEN latest.payload #> '{data,models}' ELSE '[]'::jsonb END) AS entry(model) WHERE model->>'model_name'=$3)`

type draftImagePilotRow struct {
	plan                                            DraftImagePilotPlan
	catalogVersion                                  string
	rule, source, spec, request, response, contract []byte
	passedCapability, singleCapability              bool
}

func readDraftImagePilot(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, offeringID string) (DraftImagePilotPlan, error) {
	var row draftImagePilotRow
	p := &row.plan
	err := db.QueryRow(ctx, readDraftImagePilotQuery, offeringID, AICostPrimaryScope, draftImageModel, ChannelModelID(AICostPrimaryScope, draftImageModel)).
		Scan(&p.OfferingID, &p.PublicModelID, &p.UpstreamModelID, &p.SourceSnapshotID, &p.PriceVersionID, &p.CredentialScope,
			&row.catalogVersion, &row.rule, &row.source, &row.spec, &p.capabilityID, &row.request, &row.response, &row.contract,
			&row.passedCapability, &row.singleCapability, &p.loadedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return DraftImagePilotPlan{}, ErrReviewConflict
	}
	if err != nil {
		return DraftImagePilotPlan{}, reviewWriteError(err)
	}
	return validateDraftImagePilotRow(row)
}

func validateDraftImagePilotRow(row draftImagePilotRow) (DraftImagePilotPlan, error) {
	p := row.plan
	if !validCatalogUUID(p.OfferingID) || p.PublicModelID != ChannelModelID(AICostPrimaryScope, draftImageModel) && p.PublicModelID != p.OfferingID || p.UpstreamModelID != draftImageModel ||
		!validCatalogUUID(p.SourceSnapshotID) || !validCatalogUUID(p.PriceVersionID) || p.CredentialScope != AICostPrimaryScope || p.loadedAt.IsZero() || !row.singleCapability {
		return DraftImagePilotPlan{}, ErrReviewConflict
	}
	var source PriceSource
	var rule pricing.Rule
	if strictJSON(row.source, &source) != nil || hasDuplicateJSONKeys(row.source) ||
		strictJSON(row.rule, &rule) != nil || hasDuplicateJSONKeys(row.rule) || rule.Unit != pricing.Request ||
		source.Provider != "aicost" || source.SnapshotID != p.SourceSnapshotID || source.ModelID != p.UpstreamModelID ||
		source.CatalogVersion != row.catalogVersion || !equalCatalogJSON(source.Specification, row.spec) ||
		source.Group != draftImageGroup || source.PriceMultiplier == "" || source.AICostBilling == nil ||
		source.AICostBilling.Group != source.Group || source.AICostBilling.QuotaPerUSD == 0 || source.AICostBilling.MarkupPercent == "" {
		return DraftImagePilotPlan{}, ErrReviewConflict
	}
	billing := source.AICostBilling
	spec, err := decodeAICostPricingSpec(row.spec)
	if err != nil || spec.ID != p.UpstreamModelID || spec.capability() != draftImageCapability ||
		!slices.Contains(spec.EndpointTypes, "image-generation") {
		return DraftImagePilotPlan{}, ErrReviewConflict
	}
	upstream, err := spec.usdPricing(source.Group, billing.QuotaPerUSD)
	// Match the prior verified primary-route charge. A zero-cost or higher-cost
	// catalog change needs explicit review before this narrow pilot can run.
	if err != nil || upstream.Unit() != pricing.Request || upstream.fixed.Sign() <= 0 || upstream.fixed.Cmp(big.NewRat(7, 1000)) > 0 {
		return DraftImagePilotPlan{}, ErrReviewConflict
	}
	for group := range spec.enabledGroups {
		if group == source.Group {
			continue
		}
		// The ledger has no group. Exact cost must discriminate the reviewed
		// route from all other independently priced choices.
		if other, err := spec.usdPricing(group, billing.QuotaPerUSD); err == nil && other.fixed.Cmp(upstream.fixed) <= 0 {
			return DraftImagePilotPlan{}, ErrReviewConflict
		}
	}
	derived, group, err := billing.lowestPricingRule(row.spec, source.PriceMultiplier)
	if err != nil || derived != rule || group != source.Group {
		return DraftImagePilotPlan{}, ErrReviewConflict
	}
	p.Group, p.QuotaPerUSD, p.Pricing, p.Settings = group, billing.QuotaPerUSD, upstream, fixedDraftImageSettings()
	capability := draftImageReviewCapability(group, p.QuotaPerUSD)
	if p.capabilityID != "" && (!validCatalogUUID(p.capabilityID) || !row.passedCapability ||
		!equalCatalogJSON(row.request, capability.RequestSchema) || !equalCatalogJSON(row.response, capability.ResponseSchema) ||
		!equalCatalogJSON(row.contract, draftImageStoredConstraints(capability))) {
		return DraftImagePilotPlan{}, ErrReviewConflict
	}
	if _, _, err := publicationPrice(p.PriceVersionID, draftImageCapability, draftImageCapability, capability.Constraints,
		pricing.Version{OfferingID: p.OfferingID, ID: p.PriceVersionID, Rule: rule}); err != nil {
		return DraftImagePilotPlan{}, ErrReviewConflict
	}
	encoded, err := json.Marshal([]any{p.OfferingID, p.PublicModelID, p.UpstreamModelID, p.SourceSnapshotID, p.PriceVersionID,
		p.CredentialScope, p.capabilityID, p.Settings, capability, json.RawMessage(row.source), rule})
	if err != nil {
		return DraftImagePilotPlan{}, ErrReviewConflict
	}
	digest := sha256.Sum256(encoded)
	p.configurationDigest = hex.EncodeToString(digest[:])
	return p, nil
}

func draftImageParameters(s DraftImagePilotSettings) map[string]any {
	return map[string]any{"n": s.N, "size": s.Size, "quality": s.Quality, "output_format": s.OutputFormat, "moderation": s.Moderation}
}

func draftImageReviewCapability(group string, quotaPerUSD uint64) *ModelCapabilityImport {
	settings := fixedDraftImageSettings()
	parameters := draftImageParameters(settings)
	quote := make(map[string]pricing.ParameterSpec, len(parameters))
	properties := make(map[string]any, len(parameters)+1)
	properties["prompt"] = map[string]any{"type": "string", "minLength": 1}
	for name, value := range parameters {
		if text, ok := value.(string); ok {
			quote[name] = pricing.ParameterSpec{Values: []string{text}}
			properties[name] = map[string]any{"type": "string", "const": text}
		} else {
			quote[name] = pricing.ParameterSpec{Minimum: 1, Maximum: 1}
			properties[name] = map[string]any{"type": "integer", "const": 1}
		}
	}
	request, _ := json.Marshal(map[string]any{
		"type": "object", "additionalProperties": false, "properties": properties,
		"required": []string{"prompt", "n", "size", "quality", "output_format", "moderation"},
	})
	constraints, _ := json.Marshal(map[string]any{
		"aicost_billing": map[string]any{"group": group, "quota_per_usd": quotaPerUSD},
		"quote_contract": map[string]any{"fixed_maximum": 1, "platform_maximum": 1, "parameters": quote},
	})
	public, _ := json.Marshal(parameters)
	return &ModelCapabilityImport{EndpointType: draftImageCapability, RequestSchema: request,
		ResponseSchema: json.RawMessage(`{"type":"object","required":["data"],"properties":{"data":{"type":"array","minItems":1,"maxItems":1,"items":{"type":"object","required":["b64_json"],"properties":{"b64_json":{"type":"string","minLength":1}}}}}}`),
		Constraints:    constraints, ReviewedPublicParameters: public, ContractPassed: true}
}

func draftImageStoredConstraints(capability *ModelCapabilityImport) []byte {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(capability.Constraints, &fields)
	fields["reviewed_public_parameters"] = capability.ReviewedPublicParameters
	encoded, _ := json.Marshal(fields)
	return encoded
}

// Upstream IDs are deduplicated by scope. Import does not store prompts, images,
// response URLs, credentials, or raw provider responses.
const insertDraftImagePilotEvidence = `INSERT INTO public.model_tests
    (id,offering_id,endpoint_type,test_status,parameters_summary,upstream_request_id,evidence,tested_by,tested_at)
    SELECT $1::uuid,$2::uuid,$3::text,'passed',$4::jsonb,$5::text,
        jsonb_build_object('credential_scope',$6::text,'upstream_model_id',$7::text,'source_snapshot_id',$8::text,
            'price_version_id',$9::text,'source_reference',$10::text,'attestation','server_pilot',
            'evidence_summary','已验证单张图片结果并按请求核对上游账单',
            'usage_reconciled',true,'result_verified',true,'group',$13::text),$11,$12
    WHERE NOT EXISTS (SELECT 1 FROM public.model_tests WHERE upstream_request_id=$5 AND evidence->>'credential_scope'=$6)
      AND NOT EXISTS (SELECT 1 FROM public.model_tests WHERE offering_id=$2 AND endpoint_type=$3 AND tested_at >= $12)
    RETURNING id::text`
