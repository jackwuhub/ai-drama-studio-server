package generation

import (
	"context"

	"ai-drama-studio-server/internal/jobs"
)

func (r repository) recordMediaRequestSettings(ctx context.Context, jobID, capability string, settings jobs.MediaRequestSettings) error {
	var available bool
	// Before migration 35, leave snapshots absent without affecting dispatch.
	if err := r.tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute
		WHERE attrelid='public.generation_jobs'::regclass AND attname='media_request_settings' AND NOT attisdropped)`).Scan(&available); err != nil || !available {
		return err
	}
	_, err := r.tx.Exec(ctx, `UPDATE public.generation_jobs SET media_request_settings=$2::jsonb
		WHERE id=$1 AND status='submitting' AND media_request_settings IS NULL`, jobID, settings.Sanitized(capability))
	return err
}
