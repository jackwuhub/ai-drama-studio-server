package adminview

import (
	"context"
	"time"

	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const userColumns = `SELECT u.id::text,u.account,u.status,
 COALESCE(w.available_points,0)::text,COALESCE(w.reserved_points,0)::text,
 (SELECT count(*)::int FROM public.api_keys k WHERE k.user_id=u.id
  AND k.status IN ('active','paused') AND (k.expires_at IS NULL OR k.expires_at>clock_timestamp())),
 (SELECT count(*)::int FROM public.activation_redemptions a WHERE a.user_id=u.id),u.created_at`
const userFrom = ` FROM public.users u LEFT JOIN public.wallets w ON w.user_id=u.id`
const userProjection = userColumns + userFrom
const userDetailQuery = userColumns + `,` + wallet.NetRechargedPointsSQL + userFrom + ` WHERE u.id=$1`

type readRepository interface {
	user(context.Context, string) (User, error)
	users(context.Context, string, int, int) (pgx.Rows, error)
	recharges(context.Context, RechargeFilter, int, int) (pgx.Rows, error)
	confirmUser(context.Context, string, string) pgx.Row
}

type poolReadRepository struct{ pool *pgxpool.Pool }

func (r poolReadRepository) user(ctx context.Context, id string) (User, error) {
	return scanUser(r.pool.QueryRow(ctx, userDetailQuery, id), true)
}
func (r poolReadRepository) users(ctx context.Context, search string, limit, offset int) (pgx.Rows, error) {
	return r.pool.Query(ctx, userProjection+` WHERE ($1='' OR position(lower($1) in u.account_normalized)>0)
 ORDER BY u.created_at DESC,u.id DESC LIMIT $2 OFFSET $3`, search, limit, offset)
}
func (r poolReadRepository) recharges(ctx context.Context, f RechargeFilter, limit, offset int) (pgx.Rows, error) {
	return r.pool.Query(ctx, `SELECT r.id::text,r.user_id::text,u.account,r.points::text,
 r.reference_amount::text,r.source,r.reason,r.external_reference,r.created_at,
 v.recovered_points::text,v.unrecovered_points::text,v.created_at
 FROM public.recharges r JOIN public.users u ON u.id=r.user_id
 LEFT JOIN public.recharge_reversals v ON v.recharge_id=r.id
 WHERE ($1='' OR u.account_normalized=lower($1)) AND ($2::timestamptz IS NULL OR r.created_at >= $2)
 AND ($3::timestamptz IS NULL OR r.created_at < $3)
 AND ($4::numeric IS NULL OR r.reference_amount >= $4) AND ($5::numeric IS NULL OR r.reference_amount <= $5)
 AND ($10='' OR ($10='manual' AND r.source='manual_recharge') OR ($10='point_code' AND r.source='point_code_recharge'))
 AND ($8='' OR strpos(lower(r.id::text),lower($8))>0)
 AND ($9='' OR ($9='credited' AND v.id IS NULL) OR ($9='reversed' AND v.id IS NOT NULL))
 ORDER BY r.created_at DESC,r.id DESC LIMIT $6 OFFSET $7`, f.Username, f.From, f.To,
		nullAmount(f.AmountMin), nullAmount(f.AmountMax), limit, offset, f.OrderNo, f.Status, f.Source)
}
func (r poolReadRepository) confirmUser(ctx context.Context, id, username string) pgx.Row {
	return r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.users
 WHERE id=$1 AND account_normalized=lower($2) AND status='active')`, id, username)
}

func scanUser(row pgx.Row, detail bool) (User, error) {
	var v User
	columns := []any{&v.ID, &v.Username, &v.Status, &v.AvailablePoints, &v.ReservedPoints,
		&v.EffectiveKeys, &v.RedeemedActivationCodes, &v.CreatedAt}
	if detail {
		columns = append(columns, &v.TotalRechargedPoints)
	}
	err := row.Scan(columns...)
	if err == nil {
		v.RemainingEffectiveKeys = max(0, 10-v.EffectiveKeys)
	}
	return v, err
}

func scanRecharge(row pgx.Row) (Recharge, error) {
	var v Recharge
	var recovered, unrecovered *string
	var reversedAt *time.Time
	err := row.Scan(&v.ID, &v.UserID, &v.Username, &v.Points, &v.ReferenceAmount,
		&v.Source, &v.Reason, &v.ExternalReference, &v.CreatedAt, &recovered, &unrecovered, &reversedAt)
	if err == nil && recovered != nil && unrecovered != nil && reversedAt != nil {
		v.Reversal = &Reversal{*recovered, *unrecovered, *reversedAt}
	}
	return v, err
}
