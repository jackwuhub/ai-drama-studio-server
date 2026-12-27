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
		AND (progress->>'stage' IS DISTINCT FROM 'caching_result' OR ($2::jsonb)->>'stage'='caching_result')`, jobID, raw)
	return err
}
