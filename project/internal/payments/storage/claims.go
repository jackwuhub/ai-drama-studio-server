package storage

import "context"

// ClaimOrders leases due rows before returning them for provider queries. The
// schedule is based on age rather than a stored attempt counter, and an expired
// lease can be recovered by any worker. Claims do not change payment state.
func (r *Repository) ClaimOrders(ctx context.Context, limit int) ([]Order, error) {
	if limit < 1 || limit > 200 {
		return nil, ErrInvalid
	}
	return queryOrders(ctx, r.pool, `WITH due AS (
		SELECT id FROM public.payment_orders WHERE status='pending' AND next_check_at<=clock_timestamp()
		ORDER BY next_check_at,id LIMIT $1 FOR UPDATE SKIP LOCKED
	), claimed AS (
		UPDATE public.payment_orders p SET next_check_at=clock_timestamp()+CASE
			WHEN p.expires_at>clock_timestamp() THEN interval '45 seconds'
			WHEN p.expires_at>clock_timestamp()-interval '1 hour' THEN interval '2 minutes'
			WHEN p.expires_at>clock_timestamp()-interval '1 day' THEN interval '15 minutes'
			ELSE interval '2 hours' END
		FROM due WHERE p.id=due.id RETURNING p.*
	) SELECT `+orderCols+` FROM claimed o JOIN public.users u ON u.id=o.user_id`, limit)
}

// ClaimRefunds uses the same atomic lease strategy, with longer follow-up
// intervals for remote refunds that remain unresolved.
func (r *Repository) ClaimRefunds(ctx context.Context, limit int) ([]Refund, error) {
	if limit < 1 || limit > 200 {
		return nil, ErrInvalid
	}
	return queryRefunds(ctx, r.pool, `WITH due AS (
		SELECT id FROM public.payment_refunds WHERE status='pending' AND next_check_at<=clock_timestamp()
		ORDER BY next_check_at,id LIMIT $1 FOR UPDATE SKIP LOCKED
	), claimed AS (
		UPDATE public.payment_refunds p SET next_check_at=clock_timestamp()+CASE
			WHEN p.created_at>clock_timestamp()-interval '1 hour' THEN interval '1 minute'
			WHEN p.created_at>clock_timestamp()-interval '1 day' THEN interval '15 minutes'
			ELSE interval '2 hours' END
		FROM due WHERE p.id=due.id RETURNING p.*
	) SELECT `+refundCols+` FROM claimed f JOIN public.payment_orders o ON o.id=f.order_id`, limit)
}
