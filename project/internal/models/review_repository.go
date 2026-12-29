package models

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// reviewQueryer is the read-only database surface used by review preflight.
// It keeps query and scan behavior independently testable without a database.
type reviewQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type postgresReviewRepository struct{ pool reviewQueryer }

type reviewTransactionStarter interface {
	Begin(context.Context) (pgx.Tx, error)
}

func (r postgresReviewRepository) beginWrite(ctx context.Context, operatorID, offeringID string) (pgx.Tx, error) {
	if err := authorizeReviewPreflight(ctx, r.pool, operatorID); err != nil {
		return nil, err
	}
	db, ok := r.pool.(reviewTransactionStarter)
	if !ok {
		return nil, ErrCatalogStorage
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	var id string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM public.operators WHERE id=$1 AND status='active' FOR SHARE`, operatorID).Scan(&id); err != nil {
		tx.Rollback(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrCatalogForbidden
		}
		return nil, ErrCatalogStorage
	}
	if err := tx.QueryRow(ctx, `SELECT id::text FROM public.model_offerings WHERE id=$1 FOR UPDATE`, offeringID).Scan(&id); err != nil {
		tx.Rollback(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrCatalogNotFound
		}
		return nil, ErrCatalogStorage
	}
	return tx, nil
}

// The offering lock serializes evidence imports, price drafts and publication.
const reviewCandidateJoins = reviewSourceJoin + reviewCapabilityJoin + reviewTestJoin

const reviewSourceJoin = `
JOIN public.upstream_catalog_snapshots s ON s.id=o.upstream_snapshot_id
    AND s.fetch_status='succeeded' AND nullif(btrim(s.source_scope),'') IS NOT NULL
    AND (s.payload->'data'->'models') @> jsonb_build_array(jsonb_build_object('model_name',o.upstream_model_id))`

const reviewCapabilityJoin = `
JOIN public.model_capabilities c ON c.offering_id=o.id AND c.test_status='passed' AND c.tested_at IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM public.model_capabilities other_c WHERE other_c.offering_id=o.id AND other_c.id<>c.id)`

const reviewTestJoin = `
JOIN public.model_tests t ON t.offering_id=o.id AND t.endpoint_type=c.endpoint_type
    AND t.test_status='passed' AND t.tested_at>=c.tested_at AND t.tested_at<=$1
    AND nullif(btrim(t.upstream_request_id),'') IS NOT NULL
    AND t.evidence->>'credential_scope'=s.source_scope AND t.evidence->>'upstream_model_id'=o.upstream_model_id
    AND (t.evidence->>'source_snapshot_id'=s.id::text OR
        (o.capability<>'text' AND NOT (t.evidence ? 'source_snapshot_id')))
    AND (o.capability<>'text' OR (jsonb_typeof(t.evidence->'source_reference')='string'
        AND nullif(btrim(t.evidence->>'source_reference'),'') IS NOT NULL
        AND jsonb_typeof(t.evidence->'token_upper_bound_reference')='string'
        AND nullif(btrim(t.evidence->>'token_upper_bound_reference'),'') IS NOT NULL))
    AND t.evidence->'usage_reconciled'='true'::jsonb AND t.evidence->'result_verified'='true'::jsonb
    AND NOT EXISTS (SELECT 1 FROM public.model_tests newer WHERE newer.offering_id=o.id AND newer.endpoint_type=c.endpoint_type
        AND (newer.tested_at,newer.id)>(t.tested_at,t.id))`

const reviewActivePrice = `p.offering_id=o.id AND p.effective_at<=$1 AND (p.retired_at IS NULL OR p.retired_at>$1)
    AND p.billing_unit IN ('token','request','image','second','tiered')
    AND NOT EXISTS (SELECT 1 FROM public.price_versions newer WHERE newer.offering_id=o.id AND newer.id<>p.id
        AND newer.effective_at<=$1 AND (newer.retired_at IS NULL OR newer.retired_at>$1)
        AND (newer.effective_at,newer.version_no)>=(p.effective_at,p.version_no))`

const publicationEvidence = `SELECT s.id::text,s.source_scope,o.upstream_model_id,o.display_name,
    COALESCE(o.public_description,''),o.id::text,o.capability,c.endpoint_type,c.request_schema,c.response_schema,
    c.constraints_json,p.billing_unit,p.pricing_rule,c.id::text,t.id::text,p.id::text,
    COALESCE(NULLIF(btrim(t.evidence->>'evidence_summary'),''),'已记录上游实测结果'), p.upstream_reference,
    COALESCE(CASE WHEN jsonb_typeof(t.evidence->'source_reference')='string' THEN t.evidence->>'source_reference' END,''),
    COALESCE(t.evidence->>'source_snapshot_id',''),
    COALESCE(CASE WHEN jsonb_typeof(t.evidence->'token_upper_bound_reference')='string'
        THEN t.evidence->>'token_upper_bound_reference' END,''),
    EXISTS (SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(s.payload->'data'->'models')='array'
        THEN s.payload->'data'->'models' ELSE '[]'::jsonb END) AS spec(value)
        WHERE spec.value->>'model_name'=o.upstream_model_id AND spec.value=p.upstream_reference->'upstream_spec')
FROM public.model_offerings o ` + reviewCandidateJoins + ` JOIN public.price_versions p ON ` + reviewActivePrice + `
WHERE o.id=$2 FOR SHARE OF s,c,t,p`

const insertPublicationEvidence = `INSERT INTO public.model_publication_reviews
    (id,offering_id,decision,evidence_summary,reviewed_by,source_snapshot_id,credential_scope,upstream_model_id,
    reviewed_display_name,reviewed_public_description,reviewed_public_model_id,reviewed_capability,reviewed_endpoint_type,
    capability_id,reviewed_request_schema,reviewed_response_schema,reviewed_constraints,reviewed_public_parameters,test_id,
    test_credential_scope,test_upstream_model_id,price_version_id,reviewed_billing_unit,reviewed_pricing_rule,max_points,public_price_rule,
    source_reviewed,public_copy_reviewed,upstream_visible,adapter_reviewed,contract_passed,usage_reconciled,result_verified,
    conversion_verified,upper_bound_verified,price_public_copy_reviewed)
VALUES ($1,$2,'approved',$3,$4,$5,$6,$7,$8,(SELECT public_description FROM public.model_offerings WHERE id=$2),$9,$10,$11,
    $12,$13::jsonb,$14::jsonb,$15::jsonb,$16::jsonb,$17,$6,$7,$18,$19,$20::jsonb,$21::text::numeric,jsonb_build_object('rule',$22::text),
    true,true,true,true,true,true,true,true,true,true)`

func recordPublicationEvidence(ctx context.Context, tx pgx.Tx, operatorID, offeringID string, now time.Time) error {
	var snapshotID, scope, modelID, displayName, description, publicID, capability, endpoint, billingUnit string
	var capabilityID, testID, summary, testReference, testSnapshotID, tokenUpperBoundReference string
	var requestSchema, responseSchema, constraints, pricingRule, source []byte
	var specificationMatches bool
	version := pricing.Version{OfferingID: offeringID}
	if err := tx.QueryRow(ctx, publicationEvidence, now, offeringID).
		Scan(&snapshotID, &scope, &modelID, &displayName, &description, &publicID, &capability, &endpoint,
			&requestSchema, &responseSchema, &constraints, &billingUnit, &pricingRule, &capabilityID, &testID, &version.ID, &summary,
			&source, &testReference, &testSnapshotID, &tokenUpperBoundReference, &specificationMatches); err != nil {
		return reviewWriteError(err)
	}
	id, err := catalogUUID()
	if err != nil {
		return ErrCatalogStorage
	}
	unit := pricing.Unit(billingUnit)
	if strictJSON(pricingRule, &version.Rule) != nil || hasDuplicateJSONKeys(pricingRule) || version.Rule.Unit != unit ||
		!validPublicationBilling(source, constraints, snapshotID, modelID, testReference, testSnapshotID, specificationMatches, version.Rule) {
		return ErrReviewConflict
	}
	if capability == "text" && !validPublicText(tokenUpperBoundReference, 1024, true) {
		return ErrReviewConflict
	}
	var priceSource PriceSource
	if strictJSON(source, &priceSource) != nil ||
		!SupportsDispatchBilling(capability, unit, priceSource.PriceMultiplier != "") {
		return ErrReviewConflict
	}
	maxPoints, publicRule, err := publicationPrice(id, capability, endpoint, constraints, version)
	parameters := reviewCapabilityPublicParameters(constraints)
	if err != nil || !safeReviewedParameters(parameters) ||
		!validPublicCopy(displayName, description, publicRule) || !validIdentifier(publicID, 160) {
		return ErrReviewConflict
	}
	_, err = tx.Exec(ctx, insertPublicationEvidence, id, offeringID, summary, operatorID,
		snapshotID, scope, modelID, displayName, publicID, capability, endpoint, capabilityID, requestSchema, responseSchema,
		constraints, parameters, testID, version.ID, billingUnit, pricingRule, maxPoints, publicRule)
	if err != nil {
		return reviewWriteError(err)
	}
	return nil
}

func publicationPrice(id, capability, endpoint string, constraints []byte, version pricing.Version) (string, string, error) {
	if capability == "text" {
		if endpoint != "chat" {
			return "", "", ErrReviewConflict
		}
		switch version.Rule.Unit {
		case pricing.Token:
			return tokenPublicationPrice(constraints, version.Rule)
		case pricing.Request:
			if _, err := textMaximumUsage(constraints); err != nil {
				return "", "", err
			}
			points, err := pricing.Calculate(version.Rule, pricing.Usage{Requests: 1})
			if err != nil {
				return "", "", ErrReviewConflict
			}
			return points.String(), version.Rule.PerRequest + " 积分/次", nil
		default:
			return "", "", ErrReviewConflict
		}
	}
	if version.Rule.Unit == pricing.Token {
		return "", "", ErrReviewConflict
	}
	contract, err := loadQuoteContract(constraints, id, version.Rule.Unit, "")
	if err != nil {
		return "", "", ErrReviewConflict
	}
	var maximum pricing.Usage
	var publicRule string
	switch contract.Unit {
	case pricing.Request:
		maximum.Requests = 1
		publicRule = version.Rule.PerRequest + " 积分/次"
	case pricing.Image:
		maximum.Images = contract.FixedMaximum
		publicRule = version.Rule.PerImage + " 积分/张"
	case pricing.Second:
		maximum.Seconds = contract.FixedMaximum
		publicRule = version.Rule.PerSecond + " 积分/秒"
	default:
		return "", "", ErrReviewConflict
	}
	points, err := pricing.Calculate(version.Rule, maximum)
	if err != nil {
		return "", "", ErrReviewConflict
	}
	contract.ReviewMaxPoints = points.String()
	if validateQuoteContract(contract, version) != nil {
		return "", "", ErrReviewConflict
	}
	return contract.ReviewMaxPoints, publicRule, nil
}

func textMaximumUsage(constraints []byte) (pricing.Usage, error) {
	var input struct {
		Maximum map[string]*uint64 `json:"token_maximum_usage"`
	}
	if strictJSON(constraints, &input) != nil || hasDuplicateJSONKeys(constraints) || len(input.Maximum) != 4 {
		return pricing.Usage{}, ErrReviewConflict
	}
	uncached, output := input.Maximum["uncached_input"], input.Maximum["output"]
	read, write := input.Maximum["cache_read"], input.Maximum["cache_write"]
	if uncached == nil || output == nil || read == nil || write == nil || *uncached == 0 || *output == 0 {
		return pricing.Usage{}, ErrReviewConflict
	}
	return pricing.Usage{UncachedInput: *uncached, Output: *output, CacheRead: *read, CacheWrite: *write}, nil
}

func tokenPublicationPrice(constraints []byte, rule pricing.Rule) (string, string, error) {
	maximum, err := textMaximumUsage(constraints)
	if err != nil {
		return "", "", err
	}
	points, err := pricing.Calculate(rule, maximum)
	if err != nil {
		return "", "", ErrReviewConflict
	}
	r := rule.MillionTokenRates()
	publicRule := "每百万 Token 积分：未缓存输入 " + r.Per1000000UncachedInput + "，输出 " + r.Per1000000Output
	if r.IsTwoRateToken() {
		publicRule = "每百万 Token 积分：输入（含缓存） " + r.Per1000000Input + "，输出 " + r.Per1000000Output
	}
	if r.Per1000000CacheRead != "" {
		publicRule += "，缓存读取 " + r.Per1000000CacheRead
	}
	if r.Per1000000CacheWrite != "" {
		publicRule += "，缓存写入 " + r.Per1000000CacheWrite
	}
	return points.String(), publicRule, nil
}

func validPublicationBilling(rawSource, constraints []byte, snapshotID, modelID, testReference, testSnapshotID string, specificationMatches bool, rule pricing.Rule) bool {
	var source PriceSource
	var reviewed struct {
		Billing *struct {
			Group       string `json:"group"`
			QuotaPerUSD uint64 `json:"quota_per_usd"`
		} `json:"aicost_billing"`
	}
	if strictJSON(rawSource, &source) != nil {
		return false
	}
	if source.AICostBilling == nil {
		return true
	}
	if strictJSON(constraints, &reviewed) != nil || reviewed.Billing == nil {
		return false
	}
	billing := reviewed.Billing
	if source.Provider != "aicost" || source.SnapshotID != snapshotID || source.ModelID != modelID ||
		testSnapshotID != snapshotID || !specificationMatches ||
		(source.AICostBilling.MarkupPercent == "" && testReference != source.AICostBilling.EvidenceReference) ||
		(source.AICostBilling.MarkupPercent != "" && testReference == "") ||
		source.Group != source.AICostBilling.Group ||
		billing.QuotaPerUSD == 0 || billing.QuotaPerUSD != source.AICostBilling.QuotaPerUSD {
		return false
	}
	if source.PriceMultiplier != "" {
		executionPrice, err := DecodeAICostUSDPricing(source.Specification, billing.Group, billing.QuotaPerUSD)
		if err != nil || executionPrice.Unit() != rule.Unit {
			return false
		}
		derived, group, err := source.AICostBilling.lowestPricingRule(source.Specification, source.PriceMultiplier)
		return err == nil && group == source.Group && derived == rule
	}
	if billing.Group != source.Group {
		return false
	}
	derived, err := source.AICostBilling.pricingRule(source.Specification)
	return err == nil && derived == rule
}

func (r postgresReviewRepository) importTest(ctx context.Context, operatorID, offeringID string, input ModelTestImport) (ModelTestEvidence, error) {
	tx, err := r.beginWrite(ctx, operatorID, offeringID)
	if err != nil {
		return ModelTestEvidence{}, err
	}
	defer tx.Rollback(ctx)

	var scope, modelID string
	var now time.Time
	err = tx.QueryRow(ctx, `SELECT s.source_scope,o.upstream_model_id,clock_timestamp()
		FROM public.model_offerings o JOIN public.upstream_catalog_snapshots s ON s.id=o.upstream_snapshot_id
		WHERE o.id=$1 AND s.id=$2 AND s.fetch_status='succeeded' AND nullif(btrim(s.source_scope),'') IS NOT NULL
		AND (s.payload->'data'->'models') @> jsonb_build_array(jsonb_build_object('model_name',o.upstream_model_id))
		FOR SHARE OF s`, offeringID, input.SourceSnapshotID).Scan(&scope, &modelID, &now)
	if err != nil {
		return ModelTestEvidence{}, reviewWriteError(err)
	}
	if input.TestedAt.After(now) {
		return ModelTestEvidence{}, ErrReviewConflict
	}

	capabilityID, endpoint, err := importReviewCapability(ctx, tx, operatorID, offeringID, input)
	if err != nil {
		return ModelTestEvidence{}, reviewWriteError(err)
	}
	testID, err := catalogUUID()
	if err != nil {
		return ModelTestEvidence{}, ErrCatalogStorage
	}
	var result ModelTestEvidence
	err = tx.QueryRow(ctx, `INSERT INTO public.model_tests
		(id,offering_id,endpoint_type,test_status,parameters_summary,upstream_request_id,evidence,tested_by,tested_at)
		SELECT $1::uuid,$2::uuid,$3::text,'passed',$4::jsonb,$5::text,
			jsonb_build_object('credential_scope',$6::text,'upstream_model_id',$7::text,'source_snapshot_id',$8::text,
				'attestation','operator','source_reference',$9::text,'evidence_summary',$10::text,
				'usage_reconciled',true,'result_verified',true,'token_upper_bound_reference',NULLIF($13::text,'')),$11,$12
		WHERE NOT EXISTS (SELECT 1 FROM public.model_tests WHERE offering_id=$2 AND upstream_request_id=$5
			AND evidence->>'credential_scope'=$6)
		RETURNING id::text`, testID, offeringID, endpoint, input.ParametersSummary, input.UpstreamRequestID,
		scope, modelID, input.SourceSnapshotID, input.SourceReference, input.EvidenceSummary, operatorID, input.TestedAt,
		input.TokenUpperBoundReference).Scan(&result.TestID)
	if err != nil {
		return ModelTestEvidence{}, reviewWriteError(err)
	}
	if err = tx.Commit(ctx); err != nil {
		return ModelTestEvidence{}, reviewWriteError(err)
	}
	result.CapabilityID = capabilityID
	return result, nil
}

func importReviewCapability(ctx context.Context, tx pgx.Tx, operatorID, offeringID string, input ModelTestImport) (string, string, error) {
	var id, endpoint string
	if input.Capability == nil {
		err := tx.QueryRow(ctx, `SELECT c.id::text,c.endpoint_type FROM public.model_capabilities c
			WHERE c.id=$1 AND c.offering_id=$2 AND c.test_status='passed' AND c.tested_at<=$3
			AND NOT EXISTS (SELECT 1 FROM public.model_capabilities other WHERE other.offering_id=c.offering_id AND other.id<>c.id)
			FOR SHARE OF c`, input.CapabilityID, offeringID, input.TestedAt).Scan(&id, &endpoint)
		return id, endpoint, err
	}
	id, err := catalogUUID()
	if err != nil {
		return "", "", err
	}
	c := input.Capability
	err = tx.QueryRow(ctx, `INSERT INTO public.model_capabilities
		(id,offering_id,endpoint_type,request_schema,response_schema,constraints_json,test_status,tested_at,updated_by)
		SELECT $1::uuid,$2::uuid,$3::text,$4::jsonb,$5::jsonb,$6::jsonb || jsonb_build_object('reviewed_public_parameters',$7::jsonb),'passed',$8,$9
		WHERE NOT EXISTS (SELECT 1 FROM public.model_capabilities WHERE offering_id=$2)
		RETURNING id::text,endpoint_type`, id, offeringID, c.EndpointType, c.RequestSchema, c.ResponseSchema,
		c.Constraints, c.ReviewedPublicParameters, input.TestedAt, operatorID).Scan(&id, &endpoint)
	return id, endpoint, err
}

func reviewCapabilityPublicParameters(constraints []byte) json.RawMessage {
	var input struct {
		PublicParameters json.RawMessage `json:"reviewed_public_parameters"`
	}
	if json.Unmarshal(constraints, &input) != nil {
		return nil
	}
	return input.PublicParameters
}

func reviewWriteError(err error) error {
	var pgErr *pgconn.PgError
	if errors.Is(err, ErrReviewConflict) || errors.Is(err, pgx.ErrNoRows) ||
		(errors.As(err, &pgErr) && (pgErr.Code == "23505" || pgErr.Code == "23514" || pgErr.Code == "40001")) {
		return ErrReviewConflict
	}
	if pgErr != nil {
		log.Printf("model review write failed: SQLSTATE %s", pgErr.Code)
	}
	return ErrCatalogStorage
}

func authorizeReviewPreflight(ctx context.Context, pool reviewQueryer, operatorID string) error {
	if !validCatalogUUID(operatorID) {
		return ErrCatalogInput
	}
	var active bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators
		WHERE id=$1 AND status='active')`, operatorID).Scan(&active); err != nil {
		return ErrCatalogStorage
	}
	if !active {
		return ErrCatalogForbidden
	}
	var available bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.model_publication_reviews') IS NOT NULL
		AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=3)`).Scan(&available); err != nil {
		return ErrCatalogStorage
	}
	if !available {
		return ErrReviewUnavailable
	}
	return nil
}

const modelReviewPreflightQuery = `SELECT o.id::text, public.offering_legacy_model_key(o.id), ` + operatorListingStatus + `,
    s.id IS NOT NULL, COALESCE(c.id::text,''), c.constraints_json->'reviewed_public_parameters',
    COALESCE(t.id::text,''), COALESCE(p.id::text,''), o.capability, COALESCE(p.billing_unit,''),
    COALESCE(p.upstream_reference->>'price_multiplier','') <> '',
    CASE WHEN o.status='published' THEN EXISTS(SELECT 1 ` + publicModelEligibility + ` AND o.id=target.offering_id) ELSE false END,
    CASE WHEN s.id IS NOT NULL AND c.id IS NOT NULL AND t.id IS NOT NULL AND p.id IS NOT NULL THEN
        jsonb_build_object('source',p.upstream_reference,'constraints',c.constraints_json,'snapshot',s.id,
            'model',o.upstream_model_id,'reference',COALESCE(t.evidence->>'source_reference',''),
            'test_snapshot',COALESCE(t.evidence->>'source_snapshot_id',''),'rule',p.pricing_rule,
            'spec_matches',EXISTS(SELECT 1 FROM jsonb_array_elements(s.payload #> '{data,models}') spec
                WHERE spec->>'model_name'=o.upstream_model_id AND spec=p.upstream_reference->'upstream_spec')) END,
    o.listed_at IS NOT NULL
FROM public.model_offerings o
CROSS JOIN LATERAL (SELECT o.id AS offering_id) target
LEFT ` + reviewSourceJoin + `
LEFT ` + reviewCapabilityJoin + `
LEFT ` + reviewTestJoin + `
LEFT JOIN public.price_versions p ON ` + reviewActivePrice + `
WHERE ($2::uuid IS NULL OR o.id=$2::uuid)
 ORDER BY o.id LIMIT $3`

const pendingSourceSnapshotsQuery = `SELECT s.id::text, COALESCE(s.catalog_version,''), s.payload_sha256,
    CASE WHEN jsonb_typeof(s.payload->'data'->'models')='array'
        THEN jsonb_array_length(s.payload->'data'->'models') ELSE 0 END,
    (SELECT count(*)::integer FROM public.model_offerings o WHERE o.upstream_snapshot_id=s.id), s.fetched_at
FROM public.upstream_catalog_snapshots s
WHERE s.fetch_status='succeeded' AND NOT EXISTS (
    SELECT 1 FROM public.model_publication_reviews r
    WHERE r.source_snapshot_id=s.id AND r.decision='approved')
ORDER BY s.fetched_at DESC,s.id DESC LIMIT $1`

func (r postgresReviewRepository) preflight(ctx context.Context, now time.Time, id any, limit int) ([]ModelReviewPreflight, error) {
	rows, err := r.pool.Query(ctx, modelReviewPreflightQuery, now, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]ModelReviewPreflight, 0)
	for rows.Next() {
		var item ModelReviewPreflight
		var source, publishedEvidence, ledgerPriced bool
		var parameters, billingEvidence []byte
		var capabilityID, testID, capability, billingUnit string
		if err := rows.Scan(&item.OfferingID, &item.PublicModelID, &item.Status, &source, &capabilityID,
			&parameters, &testID, &item.PriceVersionID, &capability, &billingUnit, &ledgerPriced, &publishedEvidence, &billingEvidence, &item.ListedOnly); err != nil {
			return nil, err
		}
		if capabilityID != "" {
			item.CapabilityIDs = []string{capabilityID}
		}
		if testID != "" {
			item.TestIDs = []string{testID}
		}
		item.Missing = preflightMissing(item.Status == "published", source, capabilityID != "" && safeReviewedParameters(parameters),
			testID != "", item.PriceVersionID != "", publishedEvidence)
		if item.PriceVersionID != "" && !SupportsDispatchBilling(capability, pricing.Unit(billingUnit), ledgerPriced) {
			item.Missing = append(item.Missing, "unsupported_dispatch_billing")
		} else if len(billingEvidence) > 0 && !validPreflightBilling(billingEvidence) {
			item.Missing = append(item.Missing, "billing_evidence_mismatch")
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// The internal projection is used only to report a checklist code.
func validPreflightBilling(raw []byte) bool {
	var evidence struct {
		Source       json.RawMessage `json:"source"`
		Constraints  json.RawMessage `json:"constraints"`
		Snapshot     string          `json:"snapshot"`
		Model        string          `json:"model"`
		Reference    string          `json:"reference"`
		TestSnapshot string          `json:"test_snapshot"`
		Rule         json.RawMessage `json:"rule"`
		SpecMatches  bool            `json:"spec_matches"`
	}
	var rule pricing.Rule
	return json.Unmarshal(raw, &evidence) == nil && strictJSON(evidence.Rule, &rule) == nil &&
		!hasDuplicateJSONKeys(evidence.Rule) && validPublicationBilling(evidence.Source, evidence.Constraints,
		evidence.Snapshot, evidence.Model, evidence.Reference, evidence.TestSnapshot, evidence.SpecMatches, rule)
}

func (r postgresReviewRepository) pendingSnapshots(ctx context.Context, limit int) ([]PendingSourceSnapshot, error) {
	rows, err := r.pool.Query(ctx, pendingSourceSnapshotsQuery, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]PendingSourceSnapshot, 0)
	for rows.Next() {
		var item PendingSourceSnapshot
		if err := rows.Scan(&item.ID, &item.CatalogVersion, &item.SHA256, &item.ModelCount, &item.OfferingCount, &item.FetchedAt); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}
