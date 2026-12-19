package activation

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// writeRepository confines all creation/redemption transaction SQL and scans.
// Service owns the transaction, ordering, validation, and error mapping.
type writeRepository struct{ tx pgx.Tx }

func (r writeRepository) insertCreation(ctx context.Context, id, operatorID, operation, key, fingerprint string) error {
	_, err := r.tx.Exec(ctx, `INSERT INTO public.idempotency_requests
		(id,actor_type,actor_id,operation,idempotency_key,request_fingerprint,status,expires_at)
		VALUES ($1,'operator',$2,$3,$4,$5,'processing',clock_timestamp()+interval '100 years')
		ON CONFLICT (actor_type,actor_id,operation,idempotency_key) DO NOTHING`, id, operatorID, operation, key, fingerprint)
	return err
}

func (r writeRepository) lockCreation(ctx context.Context, operatorID, operation, key string) (id, fingerprint, status string, err error) {
	err = r.tx.QueryRow(ctx, `SELECT id::text,request_fingerprint,status FROM public.idempotency_requests
		WHERE actor_type='operator' AND actor_id=$1 AND operation=$2 AND idempotency_key=$3 FOR UPDATE`,
		operatorID, operation, key).Scan(&id, &fingerprint, &status)
	return
}

func (r writeRepository) finishCreation(ctx context.Context, operatorID, operation, key, codeID string) (pgconn.CommandTag, error) {
	return r.tx.Exec(ctx, `UPDATE public.idempotency_requests
		SET status='succeeded',resource_type='activation_code',resource_id=$4,response_status=201,completed_at=clock_timestamp()
		WHERE actor_type='operator' AND actor_id=$1 AND operation=$2 AND idempotency_key=$3 AND status='processing'`,
		operatorID, operation, key, codeID)
}

func (r writeRepository) operatorActive(ctx context.Context, id string) (bool, error) {
	var active bool
	err := r.tx.QueryRow(ctx, `SELECT status = 'active' FROM public.operators WHERE id = $1`, id).Scan(&active)
	return active, err
}

func (r writeRepository) lockUser(ctx context.Context, id string) (bool, error) {
	var active bool
	err := r.tx.QueryRow(ctx, `SELECT status = 'active' FROM public.users WHERE id = $1 FOR UPDATE`, id).Scan(&active)
	return active, err
}

func (r writeRepository) insertCode(ctx context.Context, id string, hash [32]byte, prefix string, d Duration, operatorID, userID string, ciphertext []byte) (bool, error) {
	var intended any
	if userID != "" {
		intended = userID
	}
	tag, err := r.tx.Exec(ctx, `INSERT INTO public.activation_codes
		(id, code_hash, code_prefix, duration_option, created_by, intended_user_id, code_ciphertext)
		VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (code_hash) DO NOTHING`, id, hash[:], prefix, string(d), operatorID, intended, ciphertext)
	return tag.RowsAffected() == 1, err
}

type lockedCode struct {
	id, prefix, duration, status string
	intended                     *string
}

func (r writeRepository) lockCode(ctx context.Context, hash [32]byte) (lockedCode, error) {
	var code lockedCode
	err := r.tx.QueryRow(ctx, `SELECT id, code_prefix, duration_option, status, intended_user_id
		FROM public.activation_codes WHERE code_hash = $1 FOR UPDATE`, hash[:]).Scan(&code.id, &code.prefix, &code.duration, &code.status, &code.intended)
	return code, err
}

func (r writeRepository) clock(ctx context.Context) (time.Time, error) {
	var now time.Time
	err := r.tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now)
	return now, err
}

func (r writeRepository) lastQueue(ctx context.Context, userID string) (int64, *time.Time, error) {
	var position int64
	var expiry *time.Time
	err := r.tx.QueryRow(ctx, `SELECT queue_position, expires_at FROM public.activation_redemptions
		WHERE user_id = $1 ORDER BY queue_position DESC LIMIT 1`, userID).Scan(&position, &expiry)
	return position, expiry, err
}

func (r writeRepository) insertRedemption(ctx context.Context, id, codeID, userID string, position int64, now, start, end time.Time) error {
	_, err := r.tx.Exec(ctx, `INSERT INTO public.activation_redemptions
		(id, activation_code_id, user_id, queue_position, redeemed_at, effective_at, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, codeID, userID, position, now, start, end)
	return err
}

func (r writeRepository) markCodeRedeemed(ctx context.Context, codeID string) (pgconn.CommandTag, error) {
	return r.tx.Exec(ctx, `UPDATE public.activation_codes SET status = 'redeemed' WHERE id = $1 AND status = 'unused'`, codeID)
}

func (r writeRepository) upsertEntitlement(ctx context.Context, userID string, end time.Time, redemptionID string) error {
	_, err := r.tx.Exec(ctx, `INSERT INTO public.user_activation_entitlements
		(user_id, continuous_expires_at, last_redemption_id) VALUES ($1,$2,$3)
		ON CONFLICT (user_id) DO UPDATE SET continuous_expires_at = EXCLUDED.continuous_expires_at,
		last_redemption_id = EXCLUDED.last_redemption_id, version = public.user_activation_entitlements.version + 1,
		updated_at = clock_timestamp()`, userID, end, redemptionID)
	return err
}
