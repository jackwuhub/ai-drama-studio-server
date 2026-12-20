package generation

import (
	"context"
	"errors"
	"time"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
)

func configuredProbeIdentity(ctx context.Context, tx pgx.Tx, publicID string) (dispatchRecord, error) {
	var target dispatchRecord
	err := tx.QueryRow(ctx, `SELECT o.upstream_model_id,COALESCE(to_jsonb(o)->>'channel_scope',''),o.status,o.capability
		FROM public.model_offerings o WHERE o.public_model_id=$1`, publicID).Scan(&target.Model, &target.Scope, &target.Status, &target.Capability)
	if errors.Is(err, pgx.ErrNoRows) {
		// Legacy catalog-only tests already checked the model type against the
		// catalog. Unsaved tests require a bound offering and reject this result.
		return dispatchRecord{Model: publicID, Scope: models.AICostPrimaryScope}, nil
	}
	if err != nil {
		return dispatchRecord{}, models.ErrCatalogStorage
	}
	if target.Model == "" || target.Scope == "" || target.Status == "retired" {
		return dispatchRecord{}, ErrOperatorProbeMode
	}
	return target, nil
}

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
	// Use the same eligible, latest review and frozen specification as legacy
	// dispatch, without calling user admission or mutating any records.
	const query = `WITH eligible AS (` + models.EligibilitySQL + `)
		SELECT eligible.capability,review.upstream_model_id,review.credential_scope,review.reviewed_constraints,
			review.reviewed_endpoint_type,` + legacyExecutionSpec + `
		FROM eligible JOIN public.model_publication_reviews review ON review.offering_id::text=eligible.id
		JOIN public.price_versions p ON p.id=review.price_version_id
		WHERE eligible.public_model_id=$2 AND review.id=(SELECT latest.id FROM public.model_publication_reviews latest
			WHERE latest.offering_id=review.offering_id ORDER BY latest.reviewed_at DESC,latest.id DESC LIMIT 1)`
	var endpoint string
	err = tx.QueryRow(ctx, query, now, modelID).Scan(&target.Capability, &target.Model, &target.Scope, &target.Constraints, &endpoint, &target.Catalog)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && len(target.Catalog) == 0 {
		return validation, target, "", models.ErrReviewUnavailable
	}
	if err != nil {
		return validation, target, "", models.ErrCatalogStorage
	}
	return validation, target, endpoint, nil
}
