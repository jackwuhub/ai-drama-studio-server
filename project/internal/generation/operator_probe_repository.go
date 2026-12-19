package generation

import (
	"context"
	"errors"
	"time"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
)

func readOperatorProbeTarget(ctx context.Context, tx pgx.Tx, modelID string) (models.ValidationContract, dispatchRecord, string, error) {
	var now time.Time
	var target dispatchRecord
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return models.ValidationContract{}, target, "", models.ErrCatalogStorage
	}
	validation, err := models.ReadValidationContract(ctx, tx, modelID, now)
	if err != nil {
		return validation, target, "", err
	}
	activation, err := models.ReadActivation(ctx, tx, modelID, now)
	if err == nil {
		target = dispatchRecord{Capability: activation.Capability, Model: activation.UpstreamModel,
			Scope: activation.CredentialScope, Catalog: activation.Catalog, Constraints: activation.Constraints}
		return validation, target, activation.Endpoint, nil
	}
	if !errors.Is(err, models.ErrReviewUnavailable) {
		return validation, target, "", err
	}
	// Use the same eligible, latest review and source catalog as legacy
	// dispatch, without calling user admission or mutating any records.
	const query = `WITH eligible AS (` + models.EligibilitySQL + `)
		SELECT eligible.capability,review.upstream_model_id,review.credential_scope,review.reviewed_constraints,
			review.reviewed_endpoint_type,(SELECT model FROM jsonb_array_elements(snapshot.payload->'data'->'models') model
			WHERE model->>'model_name'=review.upstream_model_id)
		FROM eligible JOIN public.model_publication_reviews review ON review.offering_id::text=eligible.id
		JOIN public.upstream_catalog_snapshots snapshot ON snapshot.id=review.source_snapshot_id
		WHERE eligible.public_model_id=$2 AND review.id=(SELECT latest.id FROM public.model_publication_reviews latest
			WHERE latest.offering_id=review.offering_id ORDER BY latest.reviewed_at DESC,latest.id DESC LIMIT 1)`
	var endpoint string
	err = tx.QueryRow(ctx, query, now, modelID).Scan(&target.Capability, &target.Model, &target.Scope, &target.Constraints, &endpoint, &target.Catalog)
	if errors.Is(err, pgx.ErrNoRows) {
		return validation, target, "", models.ErrReviewUnavailable
	}
	if err != nil {
		return validation, target, "", models.ErrCatalogStorage
	}
	return validation, target, endpoint, nil
}
