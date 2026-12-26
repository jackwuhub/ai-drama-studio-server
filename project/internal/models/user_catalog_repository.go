package models

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type userDirectoryRow struct {
	model                 PublicModel
	upstreamModel, markup string
	catalogPriceEvidence  []byte
	publicOverride        *string
	xiaoxiao              bool
	platformOwned         bool
	immutablePriceSource  []byte
	policyReason          string
}

func (r readRepository) userDirectoryRows(ctx context.Context, now time.Time, filter, input string) ([]userDirectoryRow, error) {
	var catalogPricing, currentPricing, receipts bool
	if err := r.db.QueryRow(ctx, `SELECT (to_regclass('public.xiaoxiao_offering_price_policies') IS NOT NULL
		AND to_regclass('public.xiaoxiao_catalog_price_observation') IS NOT NULL
		AND to_regclass('public.aicost_catalog_sync_state') IS NOT NULL),
		to_regclass('public.model_current_configurations') IS NOT NULL,
		to_regclass('public.model_source_receipts') IS NOT NULL`).Scan(&catalogPricing, &currentPricing, &receipts); err != nil {
		return nil, err
	}
	scope := `COALESCE(to_jsonb(o)->>'channel_scope','')`
	columns, joins := `'',NULL::jsonb,''`, ``
	if receipts {
		scope = `COALESCE(to_jsonb(o)->>'channel_scope',s.source_scope,'')`
		joins = ` LEFT JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id`
	}
	xiaoxiaoScope := scope + `='channel:xiaoxiao'`
	if catalogPricing {
		// Always agree with xiaoxiaoPriceObservation.fresh: a failed or
		// superseded catalog sync must not become a trusted display floor.
		columns = `COALESCE(policy.markup_percent::text,''),observation.evidence->o.upstream_model_id,COALESCE(policy.reason,'')`
		joins += ` LEFT JOIN public.xiaoxiao_offering_price_policies policy ON policy.offering_id=o.id AND policy.mode='follow'
			LEFT JOIN public.aicost_catalog_sync_state sync ON sync.source_scope='channel:xiaoxiao' AND sync.outcome='accepted'
			LEFT JOIN public.xiaoxiao_catalog_price_observation observation ON observation.singleton
				AND observation.observed_at=sync.observed_at AND observation.observed_at<=$1
				AND policy.offering_id IS NOT NULL AND o.capability<>'text' AND ` + xiaoxiaoScope
	}
	priceSource := `NULL::jsonb`
	platformOwned := `false`
	if currentPricing {
		joins += ` LEFT JOIN public.model_current_configurations c ON c.offering_id=o.id AND o.capability<>'text'` + currentConfigurationPriceJoin
		priceSource = `cp.upstream_reference`
		platformOwned = `COALESCE(c.specification->>'platform_owned'='true',false)`
	}
	query := `SELECT o.id::text,o.display_name,COALESCE(o.public_description,''),o.capability,o.published_at,
		COALESCE(o.upstream_model_id,''),to_jsonb(o)->>'operator_public_description',` + columns + `,` + xiaoxiaoScope + `,` + priceSource + `,` + platformOwned + `
		FROM public.model_offerings o` + joins + ` WHERE o.status='published' AND o.published_at<=$1` + filter
	if r.xiaoxiaoOnly {
		query += ` AND ` + xiaoxiaoScope
	}
	args := []any{now}
	if filter != "" {
		args = append(args, input)
	}
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (userDirectoryRow, error) {
		var item userDirectoryRow
		err := row.Scan(&item.model.OfferingID, &item.model.Name, &item.model.Description, &item.model.Capability,
			&item.model.PublishedAt, &item.upstreamModel, &item.publicOverride, &item.markup, &item.catalogPriceEvidence, &item.policyReason, &item.xiaoxiao, &item.immutablePriceSource, &item.platformOwned)
		return item, err
	})
}
