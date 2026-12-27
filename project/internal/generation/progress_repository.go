package generation

import "context"

func (r repository) recordProgress(ctx context.Context, jobID string, raw []byte) error {
	var available bool
	if err := r.tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute
		WHERE attrelid='public.generation_jobs'::regclass AND attname='progress' AND NOT attisdropped)`).Scan(&available); err != nil || !available {
		return err
	}
	_, err := r.tx.Exec(ctx, `UPDATE public.generation_jobs SET progress=$2::jsonb
		WHERE id=$1 AND status IN ('submitting','running','queued','submit_unknown','settlement_pending')
		AND (COALESCE(progress->>'stage','') NOT IN ('caching_result','caching_retry')
		  OR ($2::jsonb)->>'stage'='caching_retry'
		  OR (($2::jsonb)->>'stage'='caching_result' AND ($2::jsonb) ? 'percent'))`, jobID, raw)
	return err
}
