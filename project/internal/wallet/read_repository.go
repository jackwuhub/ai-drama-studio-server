package wallet

import (
	"context"
	"time"

	"ai-drama-studio-server/internal/jobstate"
	"ai-drama-studio-server/internal/modelicon"
	"github.com/jackc/pgx/v5"
)

// readQuerier is implemented by a pool and by the caller's read-only tx.
// History passes its tx so every query observes the same snapshot; balance
// retains its original single-query pool behavior.
type readQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type readRepository struct{ q readQuerier }

const manualRechargeHistorySQL = `SELECT r.id,CASE WHEN r.source='point_code_recharge' THEN 'point_code' ELSE 'manual' END::text AS source,r.points::text,r.created_at,v.recovered_points::text,
 NULL::text AS package_name,NULL::bigint AS paid_fen,CASE WHEN v.recharge_id IS NULL THEN 'credited' ELSE 'reversed' END AS status,NULL::timestamptz AS expires_at
 FROM public.recharges r LEFT JOIN public.recharge_reversals v ON v.recharge_id=r.id
 WHERE r.user_id=$1 AND r.source IN ('manual_recharge','point_code_recharge')`

const wechatRechargeHistorySQL = ` UNION ALL
 SELECT id,'wechat',points::text,created_at,NULL::text,package_name,
 CASE WHEN paid_at IS NOT NULL THEN price_fen END,status,expires_at
 FROM public.payment_orders WHERE user_id=$1`

func (r readRepository) rechargeHistory(ctx context.Context, userID, source, cursor string, limit int) (RechargeHistoryPage, error) {
	page := RechargeHistoryPage{Items: []RechargeHistoryItem{}}
	var hasPayments bool
	if err := r.q.QueryRow(ctx, `SELECT to_regclass('public.payment_orders') IS NOT NULL`).Scan(&hasPayments); err != nil {
		return page, err
	}
	projection := manualRechargeHistorySQL
	if hasPayments {
		projection += wechatRechargeHistorySQL
	}
	rows, err := r.q.Query(ctx, `WITH history AS (`+projection+`)
 SELECT id::text,source,points,created_at,recovered_points,package_name,paid_fen,status,expires_at FROM history
 WHERE NULLIF($3,'') IS NULL OR (created_at,id,source) < (SELECT created_at,id,source FROM history WHERE id=NULLIF($3,'')::uuid AND source=$2)
 ORDER BY created_at DESC,id DESC,source DESC LIMIT $4`, userID, source, cursor, limit+1)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var item RechargeHistoryItem
		if err := rows.Scan(&item.ID, &item.Source, &item.Points, &item.CreatedAt, &item.RecoveredPoints, &item.PackageName, &item.PaidFen, &item.Status, &item.ExpiresAt); err != nil {
			return page, err
		}
		page.Items = append(page.Items, item)
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		page.NextCursor = page.Items[limit-1].Source + ":" + page.Items[limit-1].ID
	}
	return page, rows.Err()
}

func (r readRepository) balance(ctx context.Context, userID string) (Balance, error) {
	var out Balance
	err := r.q.QueryRow(ctx, `SELECT COALESCE(w.available_points,0)::text,COALESCE(w.reserved_points,0)::text,
	COALESCE(w.version,0) FROM public.users u LEFT JOIN public.wallets w ON w.user_id=u.id
	WHERE u.id=$1`, userID).Scan(&out.Available, &out.Reserved, &out.Version)
	return out, err
}

func (r readRepository) userExists(ctx context.Context, userID string) (bool, error) {
	var exists bool
	err := r.q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.users WHERE id=$1)`, userID).Scan(&exists)
	return exists, err
}

// NetRechargedPointsSQL is shared by wallet and operator user detail reads.
// Both bind the account ID as the first query parameter.
const NetRechargedPointsSQL = `(COALESCE((SELECT sum(r.points) FROM public.recharges r WHERE r.user_id=$1),0)
			 - COALESCE((SELECT sum(v.recovered_points) FROM public.recharge_reversals v JOIN public.recharges r ON r.id=v.recharge_id WHERE r.user_id=$1),0)
			 + COALESCE((SELECT sum(l.delta_available+l.delta_reserved) FROM public.wallet_ledger l
			   WHERE l.user_id=$1 AND l.entry_type IN ('payment_recharge','payment_refund_capture')),0))::numeric(20,6)::text`

func (r readRepository) totals(ctx context.Context, userID string) (available, recharged, consumed string, err error) {
	err = r.q.QueryRow(ctx, `SELECT COALESCE(w.available_points,0)::text,
		`+NetRechargedPointsSQL+`,
		COALESCE((SELECT sum(j.charged_points-j.refunded_points) FROM public.generation_jobs j WHERE j.user_id=$1),0)::numeric(20,6)::text
		FROM public.users u LEFT JOIN public.wallets w ON w.user_id=u.id WHERE u.id=$1`, userID).
		Scan(&available, &recharged, &consumed)
	return
}

// Match the historical job IDs directly: current key status, model publication
// and model grants must not hide an owner's past usage. generation_jobs also
// enforces that a job's API key belongs to the same user.
const consumptionJobScope = `j.user_id=$1
		AND ($2='' OR CASE WHEN j.capability='text' THEN 'text' WHEN j.capability IN ('image_generation','image_edit') THEN 'image' ELSE 'video' END=$2)
		AND ($3::timestamptz IS NULL OR j.created_at >= $3) AND ($4::timestamptz IS NULL OR j.created_at < $4)
		AND ($5::uuid IS NULL OR j.api_key_id=$5) AND ($6::uuid IS NULL OR j.offering_id=$6)`

func consumptionJobScopeArgs(userID string, filter ConsumptionFilter) []any {
	return []any{userID, filter.Category, filter.From, filter.To, nullableID(filter.APIKeyID), nullableID(filter.OfferingID)}
}

func nullableID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

func (r readRepository) cursorCreatedAt(ctx context.Context, userID string, filter ConsumptionFilter, cursor string) (time.Time, error) {
	var at time.Time
	err := r.q.QueryRow(ctx, `SELECT j.created_at FROM public.generation_jobs j WHERE `+consumptionJobScope+` AND j.id=$7`,
		append(consumptionJobScopeArgs(userID, filter), cursor)...).Scan(&at)
	return at, err
}

func (r readRepository) usageByType(ctx context.Context, userID string) (ConsumptionByType, error) {
	var v ConsumptionByType
	err := r.q.QueryRow(ctx, `SELECT
		COALESCE(sum(charged_points-refunded_points) FILTER (WHERE capability='text'),0)::numeric(20,6)::text,
		COALESCE(sum(charged_points-refunded_points) FILTER (WHERE capability IN ('image_generation','image_edit')),0)::numeric(20,6)::text,
		COALESCE(sum(charged_points-refunded_points) FILTER (WHERE capability='video_generation'),0)::numeric(20,6)::text
		FROM public.generation_jobs WHERE user_id=$1`, userID).Scan(&v.Text, &v.Image, &v.Video)
	return v, err
}

func (r readRepository) usageByModel(ctx context.Context, userID string) ([]ModelConsumption, error) {
	rows, err := r.q.Query(ctx, `WITH totals AS (
		SELECT CASE WHEN j.capability IN ('image_generation','image_edit') THEN 'image' WHEN j.capability='video_generation' THEN 'video' ELSE 'text' END AS kind,
		j.offering_id,sum(j.charged_points-j.refunded_points) AS points
		FROM public.generation_jobs j
		WHERE j.user_id=$1 AND j.capability IN ('text','image_generation','image_edit','video_generation')
		GROUP BY 1,2 HAVING sum(j.charged_points-j.refunded_points)>0
	), ranked AS (
		SELECT *,row_number() OVER (PARTITION BY kind ORDER BY points DESC,offering_id) AS rank FROM totals
	) SELECT kind,COALESCE(offering_id::text,''),sum(points)::numeric(20,6)::text FROM (
		SELECT kind,CASE WHEN rank<=10 THEN offering_id END AS offering_id,points FROM ranked
	) grouped GROUP BY kind,offering_id ORDER BY kind,offering_id IS NULL,sum(points) DESC,offering_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ModelConsumption, 0)
	for rows.Next() {
		var v ModelConsumption
		if err := rows.Scan(&v.Type, &v.OfferingID, &v.Points); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Model options come from all distinct offerings used by this owner, not the
// current catalog or ranked/charged usage. Reject display copy containing the
// raw supplier identifier here without selecting that identifier into Go.
func (r readRepository) modelFilters(ctx context.Context, userID string) ([]ConsumptionModelFilter, error) {
	rows, err := r.q.Query(ctx, `SELECT m.id::text,
		CASE WHEN strpos(lower(m.display_name),NULLIF(lower(m.upstream_model_id),''))>0 THEN '' ELSE m.display_name END AS label
		FROM (SELECT DISTINCT offering_id FROM public.generation_jobs WHERE user_id=$1) AS history
		JOIN public.model_offerings m ON m.id=history.offering_id
		ORDER BY label,m.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ConsumptionModelFilter, 0)
	for rows.Next() {
		var v ConsumptionModelFilter
		if err := rows.Scan(&v.OfferingID, &v.Model); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r readRepository) jobs(ctx context.Context, userID string, filter ConsumptionFilter, before *time.Time, cursor string, limit int) ([]Consumption, error) {
	rows, err := r.q.Query(ctx, `SELECT j.id::text,j.offering_id::text,j.capability,j.status,j.created_at,
		j.charged_points::text,j.refunded_points::text,
		CASE WHEN job_state.settlement_status='settled' THEN j.charged_points::text END,
		j.reserved_points::text,j.due_points::text,COALESCE(p.billing_unit,to_jsonb(j) #>> '{model_billing_snapshot,billing_unit}',''),
		COALESCE((SELECT sum(l.delta_reserved) FROM public.wallet_ledger l
			WHERE l.entry_type IN ('generation_reserve','generation_provisional_hold') AND l.source_id=COALESCE(j.reservation_id,j.id) AND l.user_id=j.user_id),0)::numeric(20,6)::text,
		COALESCE(left(CASE WHEN p.id IS NOT NULL THEN p.upstream_reference #>> '{upstream_spec,icon}'
			ELSE to_jsonb(j) #>> '{model_billing_snapshot,upstream_reference,upstream_spec,icon}' END,512),''),
		job_state.delivery_status,job_state.settlement_status,COALESCE(k.alias,''),
		CASE WHEN state_call.observed_result IS NOT NULL OR NULLIF(state_call.upstream_task_id,'') IS NOT NULL
		  THEN COALESCE(state_call.observed_result,'{}'::jsonb) || jsonb_build_object('_has_task',NULLIF(state_call.upstream_task_id,'') IS NOT NULL)
		  END,u.usage_dimensions,
		CASE WHEN j.task_completed_at>=j.created_at THEN extract(epoch FROM j.task_completed_at-j.created_at)::double precision END,
		COALESCE(j.model_billing_snapshot->'pricing_rule',p.pricing_rule),
		COALESCE(j.model_billing_snapshot->'upstream_reference',p.upstream_reference),j.validated_parameters,
		COALESCE((SELECT f.matched_tier FROM public.xiaoxiao_statement_confirmations f
		  WHERE f.call_id=state_call.id AND f.request_id=state_call.upstream_request_id
		    AND f.provider_model=state_call.upstream_model_id AND state_call.reconciliation_status='matched'),''),
		CASE WHEN job_state.settlement_status='settled' OR EXISTS (
		  SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id
		    AND l.source_id=COALESCE(j.reservation_id,j.id) AND l.entry_type='generation_charge'
		) THEN GREATEST(j.charged_points-j.refunded_points,0)::numeric(20,6)::text END,
		CASE WHEN jsonb_typeof(to_jsonb(j)->'media_request_settings')='object'
		  THEN to_jsonb(j)->'media_request_settings' END
		FROM public.generation_jobs j
		LEFT JOIN public.price_versions p ON p.id=j.price_version_id AND p.offering_id=j.offering_id`+jobstate.Join+`
		LEFT JOIN public.api_keys k ON k.id=j.api_key_id AND k.user_id=j.user_id
		LEFT JOIN public.usage_records u ON u.job_id=j.id AND u.upstream_call_id=state_call.id AND u.sequence_no=1
		WHERE `+consumptionJobScope+` AND ($7::timestamptz IS NULL OR (j.created_at,j.id)<($7,$8::uuid))
		ORDER BY j.created_at DESC,j.id DESC LIMIT $9`, append(consumptionJobScopeArgs(userID, filter), before, nullableID(cursor), limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Consumption{}
	for rows.Next() {
		var v Consumption
		var observed, usage, mediaSettings []byte
		var evidence BillingEvidence
		if err = rows.Scan(&v.JobID, &v.OfferingID, &v.Type, &v.Status, &v.CalledAt, &v.ChargedPoints, &v.RefundedPoints,
			&v.ActualChargedPoints, &v.ReservedPoints, &v.DuePoints, &v.BillingUnit, &v.PrepaidPoints, &v.Icon, &v.DeliveryStatus, &v.SettlementStatus,
			&v.KeyAlias, &observed, &usage, &v.TaskSeconds, &evidence.Rule, &evidence.Source, &evidence.Parameters, &evidence.ConfirmedTier, &v.NetChargedPoints, &mediaSettings); err != nil {
			return nil, err
		}
		evidence.Usage, evidence.Observed = usage, observed
		v.BillingEvidence = &evidence
		v.setUsageDetails(observed, usage)
		v.setMediaParameters(mediaSettings, evidence.Parameters)
		v.Icon = modelicon.Public(v.Icon)
		items = append(items, v)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
