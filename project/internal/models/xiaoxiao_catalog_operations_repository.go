package models

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// xiaoxiaoOperator authorizes operations that must never read or modify a
// legacy provider's model catalog, even when an old UUID is supplied directly.
func (s CatalogStore) xiaoxiaoOperator(ctx context.Context, operator string) (pgCatalogRepository, error) {
	if !s.Available() || !validCatalogUUID(operator) {
		return pgCatalogRepository{}, ErrCatalogInput
	}
	if err := s.authorizeOperator(ctx, operator); err != nil {
		return pgCatalogRepository{}, err
	}
	repo, ok := s.repository.(pgCatalogRepository)
	if !ok {
		return pgCatalogRepository{}, ErrCatalogStorage
	}
	return repo, nil
}

func (s CatalogStore) ListOperatorXiaoxiaoSummaries(ctx context.Context, operator string, limit int) ([]CatalogSummary, error) {
	if limit < 1 || limit > 100 {
		return nil, ErrCatalogInput
	}
	r, err := s.xiaoxiaoOperator(ctx, operator)
	if err != nil {
		return nil, err
	}
	rows, err := r.pool.Query(ctx, `SELECT id::text, COALESCE(catalog_version,''), source_scope, payload_sha256,
		jsonb_array_length(payload->'data'->'models'), fetched_at FROM public.upstream_catalog_snapshots
		WHERE fetch_status='succeeded' AND source_scope=$1 AND catalog_version IS DISTINCT FROM $2
		ORDER BY fetched_at DESC, id DESC LIMIT $3`, XiaoxiaoCatalogScope, manualCatalogVersion, limit)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (CatalogSummary, error) {
		var item CatalogSummary
		err := row.Scan(&item.ID, &item.CatalogVersion, &item.SourceScope, &item.SHA256, &item.ModelCount, &item.FetchedAt)
		return item, err
	})
	if err != nil {
		return nil, ErrCatalogStorage
	}
	return items, nil
}

func (s CatalogStore) OperatorXiaoxiaoCatalogChanges(ctx context.Context, operator string) (CatalogChanges, error) {
	r, err := s.xiaoxiaoOperator(ctx, operator)
	if err != nil {
		return CatalogChanges{}, err
	}
	out := CatalogChanges{Changes: []CatalogModelChange{}}
	err = pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		out.SyncNotices, err = readPendingCatalogSyncNotices(ctx, tx, XiaoxiaoCatalogScope)
		if err != nil {
			return err
		}
		out.Changes, err = readXiaoxiaoCatalogNotices(ctx, tx)
		return err
	})
	if err != nil {
		return CatalogChanges{}, ErrCatalogStorage
	}
	return out, nil
}

func (s CatalogStore) AcknowledgeOperatorXiaoxiaoCatalogNotice(ctx context.Context, operator, id string) error {
	if !validCatalogUUID(id) {
		return ErrCatalogInput
	}
	r, err := s.xiaoxiaoOperator(ctx, operator)
	if err != nil {
		return err
	}
	return xiaoxiaoCatalogOperationError(acknowledgeXiaoxiaoCatalogNotice(ctx, r, operator, id))
}

func (s CatalogStore) ListOperatorXiaoxiaoOfferings(ctx context.Context, operator string, now time.Time) ([]OperatorOffering, error) {
	if now.IsZero() {
		return nil, ErrCatalogInput
	}
	r, err := s.xiaoxiaoOperator(ctx, operator)
	if err != nil {
		return nil, err
	}
	items, err := r.listOfferingsForScope(ctx, now, XiaoxiaoCatalogScope)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	return items, nil
}

func xiaoxiaoCatalogOperationError(err error) error {
	var blocker *ActivationBlocker
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pgx.ErrNoRows):
		return ErrCatalogNotFound
	case errors.Is(err, ErrCatalogNotFound), errors.Is(err, ErrOfferingUnavailable), errors.Is(err, ErrActivationMigrationRequired),
		errors.Is(err, ErrActivationConfiguration), errors.Is(err, ErrCurrentConfigurationConflict), errors.As(err, &blocker):
		return err
	default:
		return ErrCatalogStorage
	}
}

func lockXiaoxiaoOffering(ctx context.Context, tx pgx.Tx, offering string) error {
	var id string
	return tx.QueryRow(ctx, `SELECT o.id::text FROM public.model_offerings o
		LEFT JOIN public.model_source_receipts r ON r.id=o.upstream_snapshot_id
		WHERE o.id=$1 AND COALESCE(to_jsonb(o)->>'channel_scope',r.source_scope,'')=$2 FOR UPDATE OF o`, offering, XiaoxiaoCatalogScope).Scan(&id)
}

func (s CatalogStore) SetOperatorXiaoxiaoOfferingPublicDescription(ctx context.Context, operator, offering, description string) (string, error) {
	description, valid := operatorPublicDescription(description)
	if !valid || !validCatalogUUID(offering) {
		return "", ErrCatalogInput
	}
	r, err := s.xiaoxiaoOperator(ctx, operator)
	if err != nil {
		return "", err
	}
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := lockXiaoxiaoOffering(ctx, tx, offering); err != nil {
			return err
		}
		return setOfferingPublicDescription(ctx, tx, offering, description)
	})
	return description, xiaoxiaoCatalogOperationError(err)
}

func (s CatalogStore) SetOperatorXiaoxiaoOfferingEnabled(ctx context.Context, operator, offering string, enabled bool) error {
	if !validCatalogUUID(offering) {
		return ErrCatalogInput
	}
	r, err := s.xiaoxiaoOperator(ctx, operator)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := lockXiaoxiaoOffering(ctx, tx, offering); err != nil {
			return err
		}
		return setOfferingEnabledTx(ctx, tx, operator, offering, enabled, nil)
	})
	return xiaoxiaoCatalogOperationError(err)
}
