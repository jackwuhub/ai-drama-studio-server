package generation

import "context"

func (r repository) xiaoxiaoResponseRecoveryOwner(ctx context.Context, jobID string) (string, error) {
	var owner string
	err := r.tx.QueryRow(ctx, `SELECT j.user_id::text FROM public.generation_jobs j
	JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
	JOIN public.price_versions p ON `+dispatchPriceJoinSQL+`
	WHERE j.id=$1 AND j.capability='text' AND j.reservation_id IS NULL
	AND c.provider='xiaoxiao' AND c.credential_scope='channel:xiaoxiao'
	AND p.billing_unit='token' AND p.upstream_reference->>'billing_mode'='response_usage'
	AND c.xiaoxiao_statement_quota_per_cny IS NULL
	AND (j.api_key_id IS NULL OR EXISTS (SELECT 1 FROM public.api_keys k
	  WHERE k.id=j.api_key_id AND k.user_id=j.user_id AND k.points_limit IS NULL))`, jobID).Scan(&owner)
	return owner, err
}
