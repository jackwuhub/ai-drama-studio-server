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
	return r.removeDraftForScope(ctx, operator, offering, "")
}

func (s CatalogStore) RemoveOperatorXiaoxiaoDraft(ctx context.Context, operator, offering string) error {
	if !validCatalogUUID(offering) {
		return ErrCatalogInput
	}
	r, err := s.operatorCatalogRepository(ctx, operator)
	if err != nil {
		return err
	}
	return r.removeDraftForScope(ctx, operator, offering, XiaoxiaoCatalogScope)
}

func (r pgCatalogRepository) removeDraftForScope(ctx context.Context, operator, offering, scope string) error {
	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		switch scope {
		case XiaoxiaoCatalogScope:
			if err := lockXiaoxiaoOffering(ctx, tx, offering); err != nil {
				return err
			}
		case AICostCatalogScope:
			if err := lockAICostOperatorOffering(ctx, tx, offering); err != nil {
				return err
			}
		}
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
	var status string
	// Both saves and removal lock the offering before touching the current row.
	var listed bool
	if err := tx.QueryRow(ctx, `SELECT status, listed_at IS NOT NULL FROM public.model_offerings WHERE id=$1 FOR UPDATE`, offering).Scan(&status, &listed); err != nil {
		return err
	}
	if status == "retired" {
		return nil // Retry after a previously accepted archive.
	}
	if listed || (status != "draft" && status != "unpublished") {
		return ErrModelDraftRemovalBlocked
	}
	// Keep model identity and immutable evidence, without reading historical tables.
	_, err := tx.Exec(ctx, `UPDATE public.model_offerings SET status='retired', operator_public_description=NULL, public_description=NULL,
		updated_by=$2, updated_at=clock_timestamp() WHERE id=$1`, offering, operator)
	return err
}
