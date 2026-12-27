package models

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type userDirectoryRow struct {
	model                PublicModel
	upstreamModel        string
	publicOverride       *string
	xiaoxiao             bool
	platformOwned        bool
	immutablePriceSource []byte
	platformPriceRule    []byte
	platformPriceUnit    string
}

func (r readRepository) userDirectoryRows(ctx context.Context, now time.Time, filter, input string) ([]userDirectoryRow, error) {
	scope := `COALESCE(o.channel_scope,s.source_scope,'')`
	query := `SELECT o.id::text,o.display_name,COALESCE(o.public_description,''),o.capability,o.published_at,
		COALESCE(o.upstream_model_id,''),to_jsonb(o)->>'operator_public_description',
		` + scope + `='channel:xiaoxiao',COALESCE(c.specification->>'platform_owned'='true',false),
		` + currentReferenceSQL + `,
		CASE WHEN ` + currentConfigurationPriceEligible + ` AND ` + currentConfigurationSourceMatches + `
		THEN ` + currentRuleSQL + ` END, COALESCE(` + currentUnitSQL + `,'')
		FROM public.model_offerings o
		JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
		JOIN public.model_current_configurations c ON c.offering_id=o.id` + currentConfigurationPriceJoin + `
		WHERE o.status='published' AND o.published_at<=$1 AND c.specification->>'platform_owned'='true'
		AND s.fetch_status='succeeded' AND s.source_scope=` + scope + ` AND ` + aicostRuntimeScopeSQL(ctx)
	if r.xiaoxiaoOnly {
		query += xiaoxiaoRuntimeScopeSQL(ctx, scope)
	}
	query += filter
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
			&item.model.PublishedAt, &item.upstreamModel, &item.publicOverride, &item.xiaoxiao, &item.platformOwned,
			&item.immutablePriceSource, &item.platformPriceRule, &item.platformPriceUnit)
		return item, err
	})
}
