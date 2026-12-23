package jobs

import (
	"context"

	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

// A positive job amount is not enough: only return points actually posted in
// the immutable wallet ledger. Each charge may have used a hold, so its net
// effect is the sum of both deltas. Older jobs use their reservation as source.
const postedChargeSQL = `((j.charged_points>0 OR ` + wallet.UpstreamBillVerifiedSQL + `) AND EXISTS (
	SELECT 1 FROM public.wallet_ledger l WHERE l.entry_type='generation_charge'
	AND l.source_id=COALESCE(j.reservation_id,j.id) AND l.user_id=j.user_id
	AND -(l.delta_available+l.delta_reserved)=j.charged_points))`

type refundRepository struct{ tx pgx.Tx }

type refundableJob struct {
	userID, keyID, charged, refunded string
	hasPostedCharge                  bool
}

func (r refundRepository) lockJob(ctx context.Context, id string) (refundableJob, error) {
	var j refundableJob
	// Match settlement/admission ordering: user, job, wallet, API key. The
	// second query sees a settlement committed while waiting on the user lock.
	err := r.tx.QueryRow(ctx, `SELECT u.id::text FROM public.users u
		JOIN public.generation_jobs j ON j.user_id=u.id WHERE j.id=$1 FOR NO KEY UPDATE OF u`, id).Scan(&j.userID)
	if err != nil {
		return j, err
	}
	err = r.tx.QueryRow(ctx, `SELECT COALESCE(j.api_key_id::text,''),`+wallet.EffectiveGenerationChargeSQL+`::text,j.refunded_points::text,`+postedChargeSQL+`
		FROM public.generation_jobs j WHERE j.id=$1 AND j.user_id=$2 FOR UPDATE OF j`, id, j.userID).
		Scan(&j.keyID, &j.charged, &j.refunded, &j.hasPostedCharge)
	return j, err
}

func (r refundRepository) recordRefund(ctx context.Context, jobID, operatorID, reason string, points wallet.Amount) (string, error) {
	var id string
	err := r.tx.QueryRow(ctx, `INSERT INTO public.audit_events(id,actor_type,actor_id,action,resource_type,resource_id,outcome,metadata)
		VALUES(gen_random_uuid(),'operator',$1,'generation.refunded','generation_job',$2,'succeeded',
			jsonb_build_object('reason',$3::text,'points',$4::text)) RETURNING id::text`, operatorID, jobID, reason, points.String()).Scan(&id)
	return id, err
}

func (r refundRepository) finishRefund(ctx context.Context, jobID string, charged wallet.Amount) error {
	tag, err := r.tx.Exec(ctx, `UPDATE public.generation_jobs SET refunded_points=$2::text::numeric,updated_at=clock_timestamp() WHERE id=$1`, jobID, charged.String())
	if err == nil && tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return err
}
