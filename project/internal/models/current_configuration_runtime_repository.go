package models

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Current-config readers recheck that the trusted source still identifies this
// offering. The receipt is durable even after the imported catalog is pruned.
const currentConfigurationSourceMatches = `s.fetch_status='succeeded'
	AND s.source_scope=COALESCE(o.channel_scope,s.source_scope)
	AND ` + currentReferenceSQL + `->>'snapshot_id'=o.upstream_snapshot_id::text
	AND ` + currentReferenceSQL + `->>'model_id'=o.upstream_model_id
	AND (` + currentScopeSQL + ` IS NULL OR ` + currentScopeSQL + `=s.source_scope)`

// Whole-row lookup keeps readers compatible with schemas before the pointer
// was installed. A stale non-null pointer must not silently use mutable terms.
const currentConfigurationPriceJoin = ` LEFT JOIN public.price_versions cp
	ON cp.offering_id=c.offering_id AND cp.id=(to_jsonb(c)->>'price_version_id')::uuid
	AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=76) `

const (
	actualCatalogPublicRule = "按实际账单结算；暂无法提供价格预估"
	currentUnitSQL          = `COALESCE(cp.billing_unit,c.billing_unit)`
	currentRuleSQL          = `COALESCE(cp.pricing_rule,c.pricing_rule)`
	currentReferenceSQL     = `COALESCE(cp.upstream_reference,c.upstream_reference)`
	currentScopeSQL         = `(CASE WHEN cp.id IS NULL THEN c.verified_channel_scope ELSE cp.verified_channel_scope END)`
	// This only controls presentation. Admission separately validates the
	// frozen source, receipt identity, and supported execution contract.
	currentActualDisplaySQL = `(o.capability='text' AND ` + currentUnitSQL + `='request' AND jsonb_typeof(` + currentReferenceSQL + `->'catalog_actual_only')='object')`
)

const currentConfigurationPriceEligible = ` (NOT EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=76)
	OR to_jsonb(c)->>'price_version_id' IS NULL
	OR (cp.id IS NOT NULL AND cp.effective_at<=$1 AND (cp.retired_at IS NULL OR cp.retired_at>$1)
	 AND cp.currency_or_unit='points' AND (
	  (c.billing_unit IS NULL AND c.pricing_rule IS NULL AND c.upstream_reference IS NULL AND c.verified_channel_scope IS NULL)
	  OR (cp.billing_unit=c.billing_unit AND cp.pricing_rule=c.pricing_rule
	   AND cp.upstream_reference=c.upstream_reference AND cp.verified_channel_scope IS NOT DISTINCT FROM c.verified_channel_scope)))) `

const currentConfigurationPublicFrom = ` FROM public.model_offerings o
JOIN public.model_current_configurations c ON c.offering_id=o.id
JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id ` + currentConfigurationPriceJoin + `
 WHERE o.status='published' AND o.published_at<=$1 AND c.updated_at<=$1
	AND c.endpoint_type=CASE WHEN o.capability='text' THEN 'chat' ELSE o.capability END
	AND COALESCE(c.execution_constraints->>'publication_only','false')<>'true'
	AND ` + currentConfigurationSourceMatches + ` AND ` + currentConfigurationPriceEligible

func currentConfigurationPublicQuery(includePrice bool) string {
	description := `COALESCE(o.public_description,'')`
	if includePrice {
		description = `COALESCE(NULLIF(o.public_description,''),left(` + currentReferenceSQL + `->'upstream_spec'->>'description',1000),'')`
	}
	unit, publicRule, maxPoints := currentUnitSQL, `c.public_price_rule`, `COALESCE(c.max_points::text,'')`
	if includePrice {
		// Use the existing unquoted public price shape, not a synthetic zero or
		// stale numeric request rule. The stored execution unit stays request.
		unit = `CASE WHEN ` + currentActualDisplaySQL + ` THEN 'tiered' ELSE ` + currentUnitSQL + ` END`
		publicRule = `CASE WHEN ` + currentActualDisplaySQL + ` THEN '` + actualCatalogPublicRule + `' ELSE c.public_price_rule END`
		maxPoints = `CASE WHEN ` + currentActualDisplaySQL + ` THEN '' ELSE ` + maxPoints + ` END`
	}
	columns := `SELECT o.id::text,public.offering_legacy_model_key(o.id),o.display_name,` + description + `,o.capability,
		c.public_parameters,` + unit + `,` + publicRule + `,` + maxPoints
	if includePrice {
		columns += `, CASE WHEN ` + currentActualDisplaySQL + ` THEN NULL ELSE ` + currentRuleSQL + ` END,o.published_at,c.execution_constraints,
			COALESCE(` + currentReferenceSQL + `->>'provider'='aicost' AND public.offering_legacy_model_key(o.id)<>o.upstream_model_id
				AND public.offering_legacy_model_key(o.id)<>o.id::text AND public.offering_legacy_model_key(o.id) !~ '^mdl-[0-9a-f]{32}$' AND s.source_scope NOT LIKE 'channel:%',false),
			COALESCE(` + currentReferenceSQL + `->'upstream_spec'->>'icon',''),COALESCE(o.upstream_model_id,''),
			CASE WHEN o.capability='text' AND ` + currentUnitSQL + `='tiered' AND ` + currentScopeSQL + `=s.source_scope
				THEN jsonb_build_object('scope',s.source_scope,'reference',` + currentReferenceSQL + `) END,
			to_jsonb(o)->>'operator_public_description'`
	}
	return columns + currentConfigurationPublicFrom
}

// readCurrentActivation returns ErrReviewUnavailable only when no current row
// exists. A non-runnable current row never re-enables immutable legacy evidence.
func readCurrentActivation(ctx context.Context, db quoteReader, modelID string, now time.Time) (Activation, error) {
	return readCurrentActivationForIdentity(ctx, db, modelID, now, false)
}

func readCurrentActivationForIdentity(ctx context.Context, db quoteReader, modelID string, now time.Time, byOffering bool) (Activation, error) {
	if !validIdentifier(modelID, 160) || now.IsZero() {
		return Activation{}, ErrReviewUnavailable
	}
	predicate := legacyPublicModelIDFilter
	if byOffering {
		predicate = publicOfferingIDFilter
	}
	query := `SELECT c.config_token::text,o.capability,COALESCE(c.endpoint_type,''),COALESCE(s.source_scope,''),o.upstream_model_id,
		COALESCE(c.max_points::text,''),c.execution_constraints,COALESCE(cp.upstream_reference,c.upstream_reference)->'upstream_spec',
		COALESCE(cp.pricing_rule,c.pricing_rule),o.id::text,COALESCE(cp.version_no::bigint,c.revision),
		COALESCE(cp.effective_at,c.updated_at),COALESCE(cp.upstream_reference,c.upstream_reference),COALESCE(cp.billing_unit,c.billing_unit,''),
		COALESCE(o.status='published' AND o.published_at<=$1 AND c.updated_at<=$1
			AND c.endpoint_type=CASE WHEN o.capability='text' THEN 'chat' ELSE o.capability END
			AND ` + currentConfigurationSourceMatches + ` AND ` + currentConfigurationPriceEligible + `,false),
		COALESCE(cp.id::text,c.config_token::text),cp.retired_at
		FROM public.model_offerings o JOIN public.model_current_configurations c ON c.offering_id=o.id
		LEFT JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id ` + currentConfigurationPriceJoin + ` WHERE true` + predicate
	if _, lock := db.(pgx.Tx); lock {
		query += ` FOR SHARE OF c`
	}
	var a Activation
	var eligible bool
	var unit string
	var rawSource []byte
	var retired *time.Time
	err := db.QueryRow(ctx, query, now, modelID).Scan(&a.ID, &a.Capability, &a.Endpoint, &a.CredentialScope,
		&a.UpstreamModel, &a.MaxPoints, &a.Constraints, &a.Catalog, &a.RuleJSON, &a.Price.OfferingID,
		&a.Price.Number, &a.Price.EffectiveAt, &rawSource, &unit, &eligible, &a.Price.ID, &retired)
	if errors.Is(err, pgx.ErrNoRows) {
		return Activation{}, ErrReviewUnavailable
	}
	if err != nil {
		return Activation{}, ErrCatalogStorage
	}
	if !eligible || a.Endpoint == "" || len(a.Catalog) == 0 || !validCatalogUUID(a.ID) || !validCatalogUUID(a.Price.ID) || a.Price.Number < 1 ||
		publicationOnly(a.Constraints) || strictJSON(a.RuleJSON, &a.Price.Rule) != nil || string(a.Price.Rule.Unit) != unit ||
		validateListingRule(a.Price.Rule) != nil || strictJSON(rawSource, &a.PriceSource) != nil ||
		connectivityWire(a.Endpoint, a.Constraints) == "" {
		return Activation{}, ErrActivationConfiguration
	}
	a.CurrentConfiguration = true
	if retired != nil {
		a.Price.RetiredAt = *retired
	}
	if a.Capability != "video_generation" || VideoUpscaleResolution(a.UpstreamModel) == "" {
		if _, err := activationValidationContract(a); err != nil {
			return Activation{}, ErrActivationConfiguration
		}
	}
	return a, nil
}
