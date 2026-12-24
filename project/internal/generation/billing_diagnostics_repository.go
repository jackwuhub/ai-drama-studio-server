package generation

import "context"

func (r repository) readConfirmedXiaoxiaoCharge(ctx context.Context, jobID, owner, callID string, version, points, refunded *string) error {
	return r.tx.QueryRow(ctx, `SELECT COALESCE(j.price_version_id::text,''),j.charged_points::text,j.refunded_points::text
		 FROM public.generation_jobs j JOIN public.xiaoxiao_statement_confirmations f ON f.call_id=$3
		 WHERE j.id=$1 AND j.user_id=$2
		 AND EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id AND l.source_id=j.id AND l.entry_type='generation_charge')`,
		jobID, owner, callID).Scan(version, points, refunded)
}
