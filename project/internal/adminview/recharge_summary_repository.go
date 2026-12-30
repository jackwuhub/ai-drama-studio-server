package adminview

import (
	"context"
	"strings"
	"time"
)

// RechargeSummaryFilter follows the combined operator recharge list.
type RechargeSummaryFilter struct {
	Username, Source, Status, OrderNo string
	From, To                          *time.Time
}

type RechargeSummary struct {
	Points     string `json:"points"`
	PaidAmount string `json:"paid_amount"`
}

// Gross totals include credited manual grants and verified payments, including
// records subsequently reversed or refunded. Manual reference amounts are never paid money.
func (r poolReadRepository) rechargeSummary(ctx context.Context, f RechargeSummaryFilter) (RechargeSummary, error) {
	var out RechargeSummary
	err := r.pool.QueryRow(ctx, `
		SELECT COALESCE(sum(points),0)::text, (COALESCE(sum(paid_fen),0)/100)::numeric(30,2)::text
		FROM (
			SELECT r.points, 0::numeric AS paid_fen
			FROM public.recharges r JOIN public.users u ON u.id=r.user_id
			LEFT JOIN public.recharge_reversals v ON v.recharge_id=r.id
			WHERE ($2='' OR ($2='manual' AND r.source='manual_recharge') OR ($2='point_code' AND r.source='point_code_recharge')) AND ($1='' OR u.account_normalized=lower($1))
			  AND ($3='' OR $3=CASE WHEN v.id IS NULL THEN 'credited' ELSE 'reversed' END)
			  AND ($4='' OR strpos(lower(r.id::text),lower($4))>0)
			  AND ($5::timestamptz IS NULL OR r.created_at >= $5)
			  AND ($6::timestamptz IS NULL OR r.created_at < $6)
			UNION ALL
			SELECT o.points::numeric, o.price_fen::numeric
			FROM public.payment_orders o JOIN public.users u ON u.id=o.user_id
			WHERE ($2='' OR $2='wechat') AND o.paid_at IS NOT NULL
			  AND ($1='' OR strpos(u.account_normalized,lower($1))>0)
			  AND ($3='' OR o.status=$3)
			  AND ($4='' OR o.transaction_id=$4 OR o.id::text=$4 OR replace(o.id::text,'-','')=$4)
			  AND ($5::timestamptz IS NULL OR o.created_at >= $5)
			  AND ($6::timestamptz IS NULL OR o.created_at < $6)
		) matched`, f.Username, f.Source, f.Status, f.OrderNo, f.From, f.To).
		Scan(&out.Points, &out.PaidAmount)
	return out, err
}

func (s *Service) RechargeSummary(ctx context.Context, f RechargeSummaryFilter) (RechargeSummary, error) {
	if s == nil || s.pool == nil || len(f.Username) > 32 || len(f.OrderNo) > 64 ||
		strings.ContainsRune(f.Username+f.OrderNo, 0) || f.From != nil && f.To != nil && !f.From.Before(*f.To) {
		return RechargeSummary{}, ErrInvalid
	}
	switch f.Source {
	case "", "manual", "wechat", "point_code":
	default:
		return RechargeSummary{}, ErrInvalid
	}
	switch f.Status {
	case "", "credited", "reversed", "pending", "paid", "refunding", "partially_refunded", "refunded", "closed":
	default:
		return RechargeSummary{}, ErrInvalid
	}
	return (poolReadRepository{pool: s.pool}).rechargeSummary(ctx, f)
}
