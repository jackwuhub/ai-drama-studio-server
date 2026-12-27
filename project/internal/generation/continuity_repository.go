package generation

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// The claim is committed before the paid call. A concurrent or interrupted
// request never starts a second recognition call.
func (s *Service) claimContinuity(ctx context.Context, key, fingerprint string) (bool, bool, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	tag, err := tx.Exec(ctx, `INSERT INTO public.skill_continuity_recognitions (request_key, request_fingerprint)
		VALUES ($1,$2) ON CONFLICT DO NOTHING`, key, fingerprint)
	if err != nil {
		return false, false, err
	}
	if tag.RowsAffected() == 1 {
		if err := tx.Commit(ctx); err != nil {
			return false, false, err
		}
		return true, false, nil
	}
	// An abandoned claim must not trigger another paid request. After the
	// maximum child execution budget, use the ordinary Skill on retry.
	if _, err := tx.Exec(ctx, `UPDATE public.skill_continuity_recognitions
		SET matched=false, completed_at=now()
		WHERE request_key=$1 AND matched IS NULL AND created_at < now() - interval '5 minutes'`, key); err != nil {
		return false, false, err
	}
	var stored string
	var matched *bool
	err = tx.QueryRow(ctx, `SELECT request_fingerprint, matched FROM public.skill_continuity_recognitions
		WHERE request_key=$1`, key).Scan(&stored, &matched)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, ErrServiceUnavailable
	}
	if err != nil {
		return false, false, err
	}
	if stored != fingerprint {
		return false, false, ErrStoreConflict
	}
	if matched == nil {
		return false, false, ErrServiceUnavailable
	}
	return false, *matched, nil
}

func (s *Service) finishContinuity(ctx context.Context, key string, matched bool) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	tag, err := tx.Exec(ctx, `UPDATE public.skill_continuity_recognitions SET matched=$2, completed_at=now()
		WHERE request_key=$1 AND matched IS NULL`, key, matched)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrStoreConflict
	}
	return tx.Commit(ctx)
}

func (r repository) attachContinuityChild(ctx context.Context, key, jobID string) error {
	tag, err := r.tx.Exec(ctx, `UPDATE public.skill_continuity_recognitions SET child_job_id=$2
		WHERE request_key=$1 AND child_job_id IS NULL AND matched IS NULL`, key, jobID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrStoreConflict
	}
	return nil
}

func (r repository) isContinuityChild(ctx context.Context, jobID string) (bool, error) {
	var internal bool
	err := r.tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.skill_continuity_recognitions
		WHERE child_job_id=$1)`, jobID).Scan(&internal)
	return internal, err
}
