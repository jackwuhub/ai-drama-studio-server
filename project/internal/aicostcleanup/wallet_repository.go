package aicostcleanup

import (
	"context"

	"github.com/jackc/pgx/v5"
)

func reconcileWallets(ctx context.Context, tx pgx.Tx) error {
	if err := execute(ctx, tx,
		step{"select generation postings", `CREATE TEMP TABLE target_ledger ON COMMIT DROP AS
			SELECT l.id,j.id AS job_id,l.user_id,l.entry_type,l.delta_available,l.delta_reserved
			FROM public.wallet_ledger l JOIN target_jobs j ON j.ledger_source=l.source_id
			WHERE l.entry_type IN ('generation_reserve','generation_charge','generation_release')
			UNION ALL SELECT l.id,a.job_id,l.user_id,l.entry_type,l.delta_available,l.delta_reserved
			FROM public.wallet_ledger l JOIN target_refund_audits a ON a.id=l.source_id WHERE l.entry_type='generation_refund'`},
		step{"index generation postings", `ALTER TABLE target_ledger ADD PRIMARY KEY(id); CREATE INDEX ON target_ledger(job_id)`},
	); err != nil {
		return err
	}
	if err := rejectIf(ctx, tx, "verify generation postings", `SELECT EXISTS (
		SELECT 1 FROM target_ledger l JOIN target_jobs j ON j.id=l.job_id
		WHERE l.user_id<>j.user_id OR l.delta_available='NaN'::numeric OR l.delta_reserved='NaN'::numeric
		OR CASE l.entry_type
			WHEN 'generation_reserve' THEN l.delta_available+l.delta_reserved<>0 OR l.delta_reserved<0
			WHEN 'generation_release' THEN l.delta_available+l.delta_reserved<>0 OR l.delta_reserved>0
			WHEN 'generation_charge' THEN l.delta_available+l.delta_reserved>0 OR l.delta_reserved>0
			ELSE l.delta_available<=0 OR l.delta_reserved<>0 END
		UNION ALL SELECT 1 FROM target_jobs j LEFT JOIN target_ledger l ON l.job_id=j.id
		GROUP BY j.id,j.reserved_points,j.charged_points,j.refunded_points
		HAVING j.reserved_points='NaN'::numeric OR j.charged_points='NaN'::numeric OR j.refunded_points='NaN'::numeric
		OR j.refunded_points>j.charged_points
		OR j.reserved_points<>COALESCE(sum(l.delta_reserved),0)
		OR j.charged_points<>COALESCE(-sum(l.delta_available+l.delta_reserved) FILTER (WHERE l.entry_type='generation_charge'),0)
		OR j.refunded_points<>COALESCE(sum(l.delta_available) FILTER (WHERE l.entry_type='generation_refund'),0)
		UNION ALL SELECT 1 FROM target_reservations r JOIN target_jobs j ON j.reservation_id=r.id
		WHERE r.amount='NaN'::numeric OR j.reserved_points<>CASE WHEN r.status='reserved' THEN r.amount ELSE 0 END
		UNION ALL SELECT 1 FROM target_jobs j JOIN public.wallet_ledger l ON l.source_id=j.id
		WHERE j.reservation_id IS NOT NULL AND l.entry_type IN ('generation_reserve','generation_charge','generation_release')
	)`, ErrWalletInvariant); err != nil {
		return err
	}
	if err := execute(ctx, tx,
		step{"compute wallet changes", `CREATE TEMP TABLE wallet_deltas ON COMMIT DROP AS
			SELECT user_id,sum(delta_available) AS available,sum(delta_reserved) AS reserved FROM target_ledger GROUP BY user_id`},
		step{"compute API-key changes", `CREATE TEMP TABLE key_deltas ON COMMIT DROP AS
			SELECT api_key_id,user_id,sum(charged_points-refunded_points) AS consumed,
			sum(CASE WHEN reservation_id IS NOT NULL THEN reserved_points ELSE 0 END) AS reserved
			FROM target_jobs WHERE api_key_id IS NOT NULL GROUP BY api_key_id,user_id
			HAVING sum(charged_points-refunded_points)<>0 OR sum(CASE WHEN reservation_id IS NOT NULL THEN reserved_points ELSE 0 END)<>0`},
		// Subtract only the removed prefix from each retained snapshot. This
		// preserves immutable deltas and leaves earlier snapshots unchanged.
		step{"stage wallet history", `CREATE TEMP TABLE wallet_history ON COMMIT DROP AS
			SELECT l.id,l.user_id,l.available_after,l.reserved_after,t.id IS NOT NULL AS dropped,
				sum(l.delta_available) OVER w AS before_available,sum(l.delta_reserved) OVER w AS before_reserved,
				sum(CASE WHEN t.id IS NULL THEN l.delta_available ELSE 0 END) OVER w AS after_available,
				sum(CASE WHEN t.id IS NULL THEN l.delta_reserved ELSE 0 END) OVER w AS after_reserved
			FROM public.wallet_ledger l JOIN wallet_deltas d ON d.user_id=l.user_id LEFT JOIN target_ledger t ON t.id=l.id
			WINDOW w AS (PARTITION BY l.user_id ORDER BY l.occurred_at,l.created_at,l.id ROWS UNBOUNDED PRECEDING)`},
	); err != nil {
		return err
	}
	if err := rejectIf(ctx, tx, "verify wallet history and key balances", `SELECT EXISTS (
		SELECT 1 FROM wallet_history h WHERE h.before_available='NaN'::numeric OR h.before_reserved='NaN'::numeric
			OR h.before_available<>h.available_after OR h.before_reserved<>h.reserved_after OR (NOT h.dropped AND h.after_reserved<0)
		UNION ALL SELECT 1 FROM wallet_deltas d LEFT JOIN public.wallets w ON w.user_id=d.user_id
		LEFT JOIN (SELECT l.user_id,sum(l.delta_available) AS available,sum(l.delta_reserved) AS reserved
			FROM public.wallet_ledger l JOIN wallet_deltas x ON x.user_id=l.user_id GROUP BY l.user_id) s ON s.user_id=d.user_id
		WHERE w.user_id IS NULL OR w.available_points<>s.available OR w.reserved_points<>s.reserved OR w.reserved_points<d.reserved
		UNION ALL SELECT 1 FROM key_deltas d LEFT JOIN public.api_keys k ON k.id=d.api_key_id AND k.user_id=d.user_id
		WHERE k.id IS NULL OR k.consumed_points='NaN'::numeric OR k.reserved_points='NaN'::numeric
		OR k.consumed_points<d.consumed OR k.reserved_points<d.reserved
	)`, ErrWalletInvariant); err != nil {
		return err
	}
	return execute(ctx, tx,
		step{"adjust retained wallet snapshots", `UPDATE public.wallet_ledger l SET available_after=h.after_available,reserved_after=h.after_reserved
			FROM wallet_history h WHERE h.id=l.id AND NOT h.dropped
			AND (l.available_after,l.reserved_after) IS DISTINCT FROM (h.after_available,h.after_reserved)`},
		step{"remove test wallet entries", `DELETE FROM public.wallet_ledger l USING target_ledger t WHERE l.id=t.id`},
		step{"adjust wallet balances", `UPDATE public.wallets w SET available_points=w.available_points-d.available,reserved_points=w.reserved_points-d.reserved,
			version=version+1,updated_at=clock_timestamp() FROM wallet_deltas d WHERE w.user_id=d.user_id AND (d.available<>0 OR d.reserved<>0)`},
		step{"adjust key balances", `UPDATE public.api_keys k SET consumed_points=k.consumed_points-d.consumed,reserved_points=k.reserved_points-d.reserved
			FROM key_deltas d WHERE k.id=d.api_key_id AND k.user_id=d.user_id`},
	)
}
