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
	AND c.upstream_reference->>'snapshot_id'=o.upstream_snapshot_id::text
	AND c.upstream_reference->>'model_id'=o.upstream_model_id
	AND (c.verified_channel_scope IS NULL OR c.verified_channel_scope=s.source_scope)`

const currentConfigurationPublicFrom = ` FROM public.model_offerings o
JOIN public.model_current_configurations c ON c.offering_id=o.id
JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
WHERE o.status='published' AND o.published_at<=$1 AND c.updated_at<=$1
	AND c.endpoint_type=CASE WHEN o.capability='text' THEN 'chat' ELSE o.capability END
	AND ` + currentConfigurationSourceMatches + ` `

func currentConfigurationPublicQuery(includePrice bool) string {
	description := `COALESCE(o.public_description,'')`
	if includePrice {
		description = `COALESCE(NULLIF(o.public_description,''),left(c.upstream_reference->'upstream_spec'->>'description',1000),'')`
	}
	columns := `SELECT o.id::text,o.public_model_id,o.display_name,` + description + `,o.capability,
		c.public_parameters,c.billing_unit,c.public_price_rule,COALESCE(c.max_points::text,'')`
	if includePrice {
		columns += `, c.pricing_rule,o.published_at,c.execution_constraints,
			COALESCE(c.upstream_reference->>'provider'='aicost' AND o.public_model_id<>o.upstream_model_id
				AND o.public_model_id !~ '^mdl-[0-9a-f]{32}$' AND s.source_scope NOT LIKE 'channel:%',false),
			COALESCE(c.upstream_reference->'upstream_spec'->>'icon',''),COALESCE(o.upstream_model_id,''),
			CASE WHEN o.capability='text' AND c.billing_unit='tiered' AND c.verified_channel_scope=s.source_scope
				THEN jsonb_build_object('scope',s.source_scope,'reference',c.upstream_reference) END,
			to_jsonb(o)->>'operator_public_description'`
	}
	return columns + currentConfigurationPublicFrom
}

// readCurrentActivation returns ErrReviewUnavailable only when no current row
// exists. A non-runnable current row never re-enables immutable legacy evidence.
func readCurrentActivation(ctx context.Context, db quoteReader, modelID string, now time.Time) (Activation, error) {
	if !validIdentifier(modelID, 160) || now.IsZero() {
		return Activation{}, ErrReviewUnavailable
	}
	query := `SELECT c.config_token::text,o.capability,COALESCE(c.endpoint_type,''),COALESCE(s.source_scope,''),o.upstream_model_id,
		COALESCE(c.max_points::text,''),c.execution_constraints,c.upstream_reference->'upstream_spec',c.pricing_rule,
		o.id::text,c.revision,c.updated_at,c.upstream_reference,COALESCE(c.billing_unit,''),
		COALESCE(o.status='published' AND o.published_at<=$1 AND c.updated_at<=$1
			AND c.endpoint_type=CASE WHEN o.capability='text' THEN 'chat' ELSE o.capability END
			AND ` + currentConfigurationSourceMatches + `,false)
		FROM public.model_offerings o JOIN public.model_current_configurations c ON c.offering_id=o.id
		LEFT JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id WHERE o.public_model_id=$2`
	if _, lock := db.(pgx.Tx); lock {
		query += ` FOR SHARE OF c`
	}
	var a Activation
	var eligible bool
	var unit string
	var rawSource []byte
	err := db.QueryRow(ctx, query, now, modelID).Scan(&a.ID, &a.Capability, &a.Endpoint, &a.CredentialScope,
		&a.UpstreamModel, &a.MaxPoints, &a.Constraints, &a.Catalog, &a.RuleJSON, &a.Price.OfferingID,
		&a.Price.Number, &a.Price.EffectiveAt, &rawSource, &unit, &eligible)
	if errors.Is(err, pgx.ErrNoRows) {
		return Activation{}, ErrReviewUnavailable
	}
	if err != nil {
		return Activation{}, ErrCatalogStorage
	}
	if !eligible || a.Endpoint == "" || len(a.Catalog) == 0 || !validCatalogUUID(a.ID) || a.Price.Number < 1 ||
		publicationOnly(a.Constraints) || strictJSON(a.RuleJSON, &a.Price.Rule) != nil || string(a.Price.Rule.Unit) != unit ||
		validateListingRule(a.Price.Rule) != nil || strictJSON(rawSource, &a.PriceSource) != nil ||
		connectivityWire(a.Endpoint, a.Constraints) == "" {
		return Activation{}, ErrActivationConfiguration
	}
	a.CurrentConfiguration, a.Price.ID = true, a.ID
	if a.Capability != "video_generation" || VideoUpscaleResolution(a.UpstreamModel) == "" {
		if _, err := activationValidationContract(a); err != nil {
			return Activation{}, ErrActivationConfiguration
		}
	}
	return a, nil
}
