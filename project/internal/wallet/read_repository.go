package wallet

import (
	"context"
	"time"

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

func (r readRepository) totals(ctx context.Context, userID string) (available, recharged, consumed string, err error) {
	err = r.q.QueryRow(ctx, `SELECT COALESCE(w.available_points,0)::text,
		(COALESCE((SELECT sum(r.points) FROM public.recharges r WHERE r.user_id=$1),0)
			 - COALESCE((SELECT sum(v.recovered_points) FROM public.recharge_reversals v JOIN public.recharges r ON r.id=v.recharge_id WHERE r.user_id=$1),0))::numeric(20,6)::text,
		COALESCE((SELECT sum(j.charged_points-j.refunded_points) FROM public.generation_jobs j WHERE j.user_id=$1),0)::numeric(20,6)::text
		FROM public.users u LEFT JOIN public.wallets w ON w.user_id=u.id WHERE u.id=$1`, userID).
		Scan(&available, &recharged, &consumed)
	return
}

func (r readRepository) cursorCreatedAt(ctx context.Context, cursor, userID string) (time.Time, error) {
	var at time.Time
	err := r.q.QueryRow(ctx, `SELECT created_at FROM public.generation_jobs WHERE id=$1 AND user_id=$2`, cursor, userID).Scan(&at)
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
		m.public_model_id AS model,sum(j.charged_points-j.refunded_points) AS points
		FROM public.generation_jobs j JOIN public.model_offerings m ON m.id=j.offering_id
		WHERE j.user_id=$1 AND j.capability IN ('text','image_generation','image_edit','video_generation')
		GROUP BY 1,2 HAVING sum(j.charged_points-j.refunded_points)>0
	), ranked AS (
		SELECT *,row_number() OVER (PARTITION BY kind ORDER BY points DESC,model) AS rank FROM totals
	) SELECT kind,model,sum(points)::numeric(20,6)::text FROM (
		SELECT kind,CASE WHEN rank<=10 THEN model ELSE '' END AS model,points FROM ranked
	) grouped GROUP BY kind,model ORDER BY kind,model='',sum(points) DESC,model`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ModelConsumption, 0)
	for rows.Next() {
		var v ModelConsumption
		if err := rows.Scan(&v.Type, &v.Model, &v.Points); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r readRepository) jobs(ctx context.Context, userID string, before *time.Time, cursor, category string, limit int, dates ConsumptionDates) ([]Consumption, error) {
	rows, err := r.q.Query(ctx, `SELECT j.id::text,m.public_model_id,j.capability,j.status,j.created_at,
		j.charged_points::text,j.refunded_points::text,
		CASE WHEN j.status='succeeded' OR j.charged_points>0 THEN j.charged_points::text END,
		j.reserved_points::text,j.due_points::text,COALESCE(p.billing_unit,''),
		COALESCE((SELECT l.delta_reserved FROM public.wallet_ledger l
			WHERE l.entry_type='generation_reserve' AND l.source_id=COALESCE(j.reservation_id,j.id) AND l.user_id=j.user_id),0)::numeric(20,6)::text,
		COALESCE(left(p.upstream_reference->'upstream_spec'->>'icon',512),'')
		FROM public.generation_jobs j
		JOIN public.model_offerings m ON m.id=j.offering_id
		LEFT JOIN public.price_versions p ON p.id=j.price_version_id
		WHERE j.user_id=$1 AND ($2::timestamptz IS NULL OR (j.created_at,j.id)<($2,$3::uuid))
		AND ($4='' OR CASE WHEN j.capability='text' THEN 'text' WHEN j.capability IN ('image_generation','image_edit') THEN 'image' ELSE 'video' END=$4)
		AND ($6::timestamptz IS NULL OR j.created_at >= $6) AND ($7::timestamptz IS NULL OR j.created_at < $7)
		ORDER BY j.created_at DESC,j.id DESC LIMIT $5`, userID, before, nullableCursor(cursor), category, limit, dates.From, dates.To)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Consumption{}
	for rows.Next() {
		var v Consumption
		if err = rows.Scan(&v.JobID, &v.Model, &v.Type, &v.Status, &v.CalledAt, &v.ChargedPoints, &v.RefundedPoints,
			&v.ActualChargedPoints, &v.ReservedPoints, &v.DuePoints, &v.BillingUnit, &v.PrepaidPoints, &v.Icon); err != nil {
			return nil, err
		}
		v.Icon = modelicon.Public(v.Icon)
		items = append(items, v)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
