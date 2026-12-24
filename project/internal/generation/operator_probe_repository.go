package generation

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"github.com/jackc/pgx/v5"
)

func (s *Service) recheckSavedProbeConfiguration(ctx context.Context, revision savedProbeRevision, planned dispatchRecord, operator string) error {
	if s.DB == nil {
		return ErrServiceUnavailable
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return models.ErrCatalogStorage
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if storeUUID.MatchString(revision.model) {
		var id string
		err = tx.QueryRow(ctx, `SELECT id::text FROM public.model_offerings WHERE id=$1 AND status<>'retired' FOR SHARE`, revision.model).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOperatorProbeTemplate
		}
		if err != nil {
			return models.ErrCatalogStorage
		}
	} else if _, err := tx.Exec(ctx, `SELECT public.lock_model_execution_configuration($1)`, revision.model); err != nil {
		return models.ErrCatalogStorage
	}
	draft, err := modeltemplate.ReadSavedProbeConfiguration(ctx, tx, revision.model, s.DisableModelImports, planned.Scope == models.XiaoxiaoCatalogScope)
	if err != nil {
		return err
	}
	if draft.Version != revision.version || draft.CurrentConfigurationToken != revision.token {
		return ErrOperatorProbeTemplate
	}
	target, err := configuredProbeIdentity(ctx, tx, revision.model)
	if err != nil {
		return err
	}
	if target.Model != planned.Model || target.Scope != planned.Scope {
		return ErrOperatorProbeTemplate
	}
	var operatorID string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM public.operators WHERE id=$1 AND status='active' FOR SHARE`, operator).Scan(&operatorID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return models.ErrCatalogForbidden
		}
		return models.ErrCatalogStorage
	}
	return nil
}

func configuredProbeIdentity(ctx context.Context, tx pgx.Tx, publicID string) (dispatchRecord, error) {
	var target dispatchRecord
	byOffering := storeUUID.MatchString(publicID)
	predicate := `o.id=public.offering_id_for_legacy_model_key($1)`
	if byOffering {
		predicate = `o.id=$1::uuid`
	}
	err := tx.QueryRow(ctx, `SELECT o.upstream_model_id,COALESCE(to_jsonb(o)->>'channel_scope',''),o.status,o.capability
		FROM public.model_offerings o WHERE `+predicate, publicID).Scan(&target.Model, &target.Scope, &target.Status, &target.Capability)
	if errors.Is(err, pgx.ErrNoRows) {
		if byOffering {
			return target, ErrOperatorProbeMode
		}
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
	if target.Scope == models.XiaoxiaoCatalogScope && byOffering && models.XiaoxiaoExecutionProtocol(target.Model, target.Capability, nil) == "" {
		// Non-pilot diagnostics only use the exact receipt and tariff already
		// bound to the offering; a request's edited template cannot supply it.
		c, err := models.ReadCurrentConfiguration(ctx, tx, publicID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return dispatchRecord{}, models.ErrCatalogStorage
		}
		var source models.PriceSource
		if c.HasPublicationContract() && c.VerifiedChannelScope == target.Scope && json.Unmarshal(c.UpstreamReference, &source) == nil && source.ModelID == target.Model && source.Provider == "xiaoxiao" {
			target.Catalog = source.Specification
		}
	}
	return target, nil
}

func bindConfiguredProbeImageCatalog(ctx context.Context, tx pgx.Tx, offeringID string, target *dispatchRecord) error {
	if target.Scope != models.XiaoxiaoCatalogScope || !storeUUID.MatchString(offeringID) {
		return nil
	}
	raw, err := models.ReadXiaoxiaoImageProbeCatalog(ctx, tx, target.Model, offeringID)
	if raw == nil {
		raw = json.RawMessage(`null`) // Do not fall back to a different receipt on a missing exact row.
	}
	target.xiaoxiaoProbeCatalog = raw
	return err
}

func bindConfiguredProbeVideoCatalog(ctx context.Context, tx pgx.Tx, offeringID string, target *dispatchRecord) error {
	if target.Scope != models.XiaoxiaoCatalogScope || target.Capability != "video_generation" || !storeUUID.MatchString(offeringID) {
		return nil
	}
	// A configured publication's already-bound specification takes priority;
	// for a draft, consult only that offering's exact captured provider row.
	if _, ok := models.XiaoxiaoVideoExecutionContract(target.Model, target.Catalog); ok {
		return nil
	}
	var err error
	target.xiaoxiaoProbeCatalog, err = models.ReadXiaoxiaoVideoProbeCatalog(ctx, tx, target.Model, offeringID)
	return err
}

func readOperatorProbeTarget(ctx context.Context, tx pgx.Tx, modelID string) (models.ValidationContract, dispatchRecord, string, error) {
	var now time.Time
	var target dispatchRecord
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return models.ValidationContract{}, target, "", models.ErrCatalogStorage
	}
	offeringID, err := internalOfferingID(ctx, tx, modelID)
	if err != nil {
		return models.ValidationContract{}, target, "", models.ErrCatalogStorage
	}
	if offeringID == "" {
		return models.ValidationContract{}, target, "", models.ErrReviewUnavailable
	}
	validation, err := models.ReadValidationContractByOffering(ctx, tx, offeringID, now)
	if err != nil {
		return validation, target, "", err
	}
	activation, err := models.ReadActivationByOffering(ctx, tx, offeringID, now)
	if err == nil {
		target = dispatchRecord{Capability: activation.Capability, Model: activation.UpstreamModel,
			Scope: activation.CredentialScope, Catalog: activation.Catalog, Constraints: activation.Constraints, BillingMode: activation.PriceSource.BillingMode}
		return validation, target, activation.Endpoint, nil
	}
	if !errors.Is(err, models.ErrReviewUnavailable) {
		return validation, target, "", err
	}
	// Use the same eligible, latest review and frozen specification as legacy
	// dispatch, without calling user admission or mutating any records.
	query := `WITH eligible AS (` + models.EligibilitySQL + `)
		SELECT eligible.capability,review.upstream_model_id,review.credential_scope,review.reviewed_constraints,
			review.reviewed_endpoint_type,` + legacyExecutionSpec + `
		FROM eligible JOIN public.model_publication_reviews review ON review.offering_id::text=eligible.id
		JOIN public.price_versions p ON p.id=review.price_version_id
		WHERE review.offering_id=($2::text)::uuid AND review.id=(SELECT latest.id FROM public.model_publication_reviews latest
			WHERE latest.offering_id=review.offering_id ORDER BY latest.reviewed_at DESC,latest.id DESC LIMIT 1)`
	var endpoint string
	err = tx.QueryRow(ctx, query, now, offeringID).Scan(&target.Capability, &target.Model, &target.Scope, &target.Constraints, &endpoint, &target.Catalog)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && len(target.Catalog) == 0 {
		return validation, target, "", models.ErrReviewUnavailable
	}
	if err != nil {
		return validation, target, "", models.ErrCatalogStorage
	}
	return validation, target, endpoint, nil
}
