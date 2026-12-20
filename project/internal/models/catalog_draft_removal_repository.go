package models

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var ErrModelDraftRemovalBlocked = errors.New("only an unlisted offering may be removed")
var ErrModelDraftRemovalMigration = errors.New("model draft removal migration required")

func (s CatalogStore) RemoveOperatorDraft(ctx context.Context, operator, offering string) error {
	if !s.Available() || !validCatalogUUID(operator) || !validCatalogUUID(offering) {
		return ErrCatalogInput
	}
	if err := s.authorizeOperator(ctx, operator); err != nil {
		return err
	}
	r, ok := s.repository.(interface {
		removeDraft(context.Context, string, string) error
	})
	if !ok {
		return ErrCatalogStorage
	}
	return r.removeDraft(ctx, operator, offering)
}

func (r pgCatalogRepository) removeDraft(ctx context.Context, operator, offering string) error {
	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := removeUnlistedOfferingTx(ctx, tx, operator, offering); err != nil {
			return err
		}
		current, err := currentConfigurationAvailable(ctx, tx)
		if err != nil || !current {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM public.model_current_configurations c USING public.model_offerings o
			WHERE c.offering_id=o.id AND o.id=$1 AND o.status='retired'`, offering)
		return err
	})
	var sqlErr *pgconn.PgError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pgx.ErrNoRows):
		return ErrCatalogNotFound
	case errors.Is(err, ErrModelDraftRemovalBlocked), errors.As(err, &sqlErr) && sqlErr.Code == "23503":
		return ErrModelDraftRemovalBlocked
	case errors.As(err, &sqlErr) && sqlErr.Code == "42883":
		return ErrModelDraftRemovalMigration
	default:
		return ErrCatalogStorage
	}
}

func removeUnlistedOfferingTx(ctx context.Context, tx pgx.Tx, operator, offering string) error {
	var model, status string
	if err := tx.QueryRow(ctx, `SELECT public_model_id FROM public.model_offerings WHERE id=$1`, offering).Scan(&model); err != nil {
		return err
	}
	// Configuration writers take the model advisory lock before touching the offering FK.
	if _, err := tx.Exec(ctx, `SELECT public.lock_model_execution_configuration($1)`, model); err != nil {
		return err
	}
	var listed bool
	if err := tx.QueryRow(ctx, `SELECT status, listed_at IS NOT NULL FROM public.model_offerings WHERE id=$1 AND public_model_id=$2 FOR UPDATE`, offering, model).Scan(&status, &listed); err != nil {
		return err
	}
	if status == "retired" {
		return nil // Retry after a previously accepted archive.
	}
	if listed || (status != "draft" && status != "unpublished") {
		return ErrModelDraftRemovalBlocked
	}
	var discardable bool
	if status == "draft" {
		if err := tx.QueryRow(ctx, `SELECT public.model_draft_removal_allowed($1)`, offering).Scan(&discardable); err != nil {
			return err
		}
	}
	if !discardable {
		// A retired offering is no longer selectable or publishable. Keep all
		// identifiers, activation contracts, prices and historical references.
		_, err := tx.Exec(ctx, `UPDATE public.model_offerings SET status='retired', updated_by=$2, updated_at=clock_timestamp() WHERE id=$1`, offering, operator)
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('app.discard_model_draft',$1,true)`, offering); err != nil {
		return err
	}
	for _, query := range []string{`DELETE FROM public.model_capability_template_versions WHERE offering_id=$1`, `DELETE FROM public.price_versions WHERE offering_id=$1`, `DELETE FROM public.model_offerings WHERE id=$1`} {
		if _, err := tx.Exec(ctx, query, offering); err != nil {
			return err
		}
	}
	return nil
}
