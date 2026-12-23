package models

import (
	"context"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
)

// CatalogPriceNotice exposes only the effective platform prices, not supplier
// pricing or billing and dispatch metadata. Its ID is the new price version ID.
type CatalogPriceNotice struct {
	ID               string       `json:"id"`
	ModelID          string       `json:"model_id"`
	DisplayName      string       `json:"display_name"`
	EffectiveAt      time.Time    `json:"effective_at"`
	Before           pricing.Rule `json:"before"`
	After            pricing.Rule `json:"after"`
	BeforeActualOnly bool         `json:"before_actual_only,omitempty"`
	AfterActualOnly  bool         `json:"after_actual_only,omitempty"`
}

func catalogPriceNoticesAvailable(ctx context.Context, q catalogSnapshotQueryer) (bool, error) {
	var available bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=104)
		AND to_regclass('public.aicost_catalog_price_changes') IS NOT NULL`).Scan(&available)
	return available, err
}

const effectiveCatalogPriceNoticeSQL = `FROM public.aicost_catalog_price_changes c
	JOIN public.price_versions before ON before.offering_id=c.offering_id AND before.id=c.previous_price_version_id
	JOIN public.price_versions after ON after.offering_id=c.offering_id AND after.id=c.price_version_id`

const (
	catalogNoticeBeforeActual = `COALESCE(jsonb_typeof(before.upstream_reference->'catalog_actual_only')='object',false)`
	catalogNoticeAfterActual  = `COALESCE(jsonb_typeof(after.upstream_reference->'catalog_actual_only')='object',false)`
)

const effectiveCatalogPriceNoticePredicate = `c.effective_at<=statement_timestamp() AND after.effective_at=c.effective_at
	AND before.currency_or_unit='points' AND after.currency_or_unit='points'
	AND (` + catalogNoticeBeforeActual + `<>` + catalogNoticeAfterActual + ` OR
		(NOT ` + catalogNoticeBeforeActual + ` AND NOT ` + catalogNoticeAfterActual + `
		AND (before.billing_unit,before.pricing_rule) IS DISTINCT FROM (after.billing_unit,after.pricing_rule)))`

func readPendingCatalogPriceNotices(ctx context.Context, tx pgx.Tx) ([]CatalogPriceNotice, error) {
	available, err := catalogPriceNoticesAvailable(ctx, tx)
	if err != nil || !available {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT c.price_version_id::text, o.upstream_model_id, o.display_name, c.effective_at,
		CASE WHEN `+catalogNoticeBeforeActual+` THEN '{"unit":"tiered"}'::jsonb ELSE before.pricing_rule END,
		CASE WHEN `+catalogNoticeAfterActual+` THEN '{"unit":"tiered"}'::jsonb ELSE after.pricing_rule END,
		`+catalogNoticeBeforeActual+`, `+catalogNoticeAfterActual+` `+effectiveCatalogPriceNoticeSQL+`
		JOIN public.model_offerings o ON o.id=c.offering_id
		WHERE c.acknowledged_at IS NULL AND `+effectiveCatalogPriceNoticePredicate+`
		ORDER BY c.effective_at DESC, c.price_version_id LIMIT 100`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (CatalogPriceNotice, error) {
		var notice CatalogPriceNotice
		err := row.Scan(&notice.ID, &notice.ModelID, &notice.DisplayName, &notice.EffectiveAt, &notice.Before, &notice.After,
			&notice.BeforeActualOnly, &notice.AfterActualOnly)
		return notice, err
	})
}

func (r pgCatalogRepository) acknowledgeCatalogPriceNotice(ctx context.Context, operatorID, id string) error {
	available, err := catalogPriceNoticesAvailable(ctx, r.pool)
	if err != nil {
		return err
	}
	if !available {
		return ErrCatalogNotFound
	}
	var exists bool
	err = r.pool.QueryRow(ctx, `WITH eligible AS (
		SELECT c.price_version_id `+effectiveCatalogPriceNoticeSQL+`
		WHERE c.price_version_id=$1 AND `+effectiveCatalogPriceNoticePredicate+`
	), acknowledged AS (
		UPDATE public.aicost_catalog_price_changes c SET acknowledged_at=clock_timestamp(), acknowledged_by=$2
		FROM eligible e WHERE c.price_version_id=e.price_version_id AND c.acknowledged_at IS NULL RETURNING c.price_version_id
	), audit AS (
		INSERT INTO public.audit_events(id,actor_type,actor_id,action,resource_type,resource_id,outcome)
		SELECT gen_random_uuid(),'operator',$2,'model.catalog_price_notice_acknowledged','model_catalog_price_notice',price_version_id,'succeeded' FROM acknowledged
	)
	SELECT EXISTS(SELECT 1 FROM eligible)`, id, operatorID).Scan(&exists)
	if err == nil && !exists {
		return ErrCatalogNotFound
	}
	return err
}
