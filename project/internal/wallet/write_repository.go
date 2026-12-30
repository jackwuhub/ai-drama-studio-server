package wallet

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// writeQuerier is implemented by both pgx pools and transactions.
type writeQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

type writeRepository struct{ q writeQuerier }

func (r writeRepository) register(ctx context.Context, actor, operation, key, hash, resource string) (string, bool, error) {
	id, err := newUUID()
	if err != nil {
		return "", false, err
	}
	_, err = r.q.Exec(ctx, `INSERT INTO public.idempotency_requests
	(id,actor_type,actor_id,operation,idempotency_key,request_fingerprint,status,expires_at)
	VALUES ($1,'operator',$2,$3,$4,$5,'processing',clock_timestamp()+interval '90 days')
	ON CONFLICT (actor_type,actor_id,operation,idempotency_key) DO NOTHING`, id, actor, operation, key, hash)
	if err != nil {
		return "", false, err
	}
	var currentHash, status, resourceID string
	err = r.q.QueryRow(ctx, `SELECT request_fingerprint,status,COALESCE(resource_id::text,'')
	FROM public.idempotency_requests WHERE actor_type='operator' AND actor_id=$1
	AND operation=$2 AND idempotency_key=$3 FOR UPDATE`, actor, operation, key).Scan(&currentHash, &status, &resourceID)
	if err != nil {
		return "", false, err
	}
	if currentHash != hash {
		return "", false, ErrConflict
	}
	if status == "succeeded" && resourceID != "" {
		return resourceID, true, nil
	}
	if status != "processing" {
		return "", false, ErrConflict
	}
	var owner string
	err = r.q.QueryRow(ctx, `SELECT id::text FROM public.idempotency_requests WHERE actor_type='operator'
	AND actor_id=$1 AND operation=$2 AND idempotency_key=$3`, actor, operation, key).Scan(&owner)
	if err != nil {
		return "", false, err
	}
	if owner != id {
		return "", false, ErrConflict
	}
	return resource, false, nil
}

func (r writeRepository) completed(ctx context.Context, actor, operation, key, resourceType, resourceID string) error {
	_, err := r.q.Exec(ctx, `UPDATE public.idempotency_requests SET status='succeeded',resource_type=$4,
	resource_id=$5,response_status=200,completed_at=clock_timestamp()
	WHERE actor_type='operator' AND actor_id=$1 AND operation=$2 AND idempotency_key=$3`, actor, operation, key, resourceType, resourceID)
	return err
}

func (r writeRepository) activeOperator(ctx context.Context, operator string) error {
	var exists bool
	if err := r.q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators WHERE id=$1 AND status='active')`, operator).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	return nil
}

func (r writeRepository) rechargeReplay(ctx context.Context, id string, out *RechargeResult) error {
	return r.q.QueryRow(ctx, `SELECT r.id::text,r.user_id::text,r.points::text,l.available_after::text FROM public.recharges r JOIN public.wallet_ledger l ON l.entry_type='manual_recharge' AND l.source_id=r.id WHERE r.id=$1`, id).Scan(&out.ID, &out.UserID, &out.Points, &out.AvailableAfter)
}

func (r writeRepository) activeUser(ctx context.Context, userID string) (string, error) {
	var account string
	err := r.q.QueryRow(ctx, `SELECT account_normalized FROM public.users WHERE id=$1 AND status='active' FOR UPDATE`, userID).Scan(&account)
	return account, err
}

func (r writeRepository) ensureWallet(ctx context.Context, userID string) error {
	_, err := r.q.Exec(ctx, `INSERT INTO public.wallets(user_id) VALUES($1) ON CONFLICT(user_id) DO NOTHING`, userID)
	return err
}

func (r writeRepository) walletForRecharge(ctx context.Context, userID string) (available, reserved string, err error) {
	err = r.q.QueryRow(ctx, `SELECT available_points::text,reserved_points::text FROM public.wallets WHERE user_id=$1 FOR UPDATE`, userID).Scan(&available, &reserved)
	return
}

func (r writeRepository) insertRecharge(ctx context.Context, id, userID, operatorID, points, reason, external, key string) error {
	_, err := r.q.Exec(ctx, `INSERT INTO public.recharges(id,user_id,operator_id,points,reference_amount,source,reason,external_reference,idempotency_key)
	VALUES($1,$2,$3,$4,$4,'manual_recharge',$5,NULLIF($6,''),$7)`, id, userID, operatorID, points, reason, external, key)
	return err
}

func (r writeRepository) updateWallet(ctx context.Context, userID, available string) error {
	_, err := r.q.Exec(ctx, `UPDATE public.wallets SET available_points=$2,version=version+1,updated_at=clock_timestamp() WHERE user_id=$1`, userID, available)
	return err
}

func (r writeRepository) insertRechargeLedger(ctx context.Context, id, userID, rechargeID, points, available, reserved string) error {
	_, err := r.q.Exec(ctx, `INSERT INTO public.wallet_ledger(id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after,description)
	VALUES($1,$2,'manual_recharge',$3,$4,0,$5,$6,'运营人工积分充值（非支付实收）')`, id, userID, rechargeID, points, available, reserved)
	return err
}

func (r writeRepository) reversalReplay(ctx context.Context, id string, out *ReverseResult) error {
	return r.q.QueryRow(ctx, `SELECT v.id::text,v.recharge_id::text,v.recovered_points::text,v.unrecovered_points::text,l.available_after::text
	FROM public.recharge_reversals v JOIN public.wallet_ledger l ON l.entry_type='recharge_reversal' AND l.source_id=v.id WHERE v.id=$1`, id).Scan(&out.ID, &out.RechargeID, &out.RecoveredPoints, &out.UnrecoveredPoints, &out.AvailableAfter)
}

func (r writeRepository) rechargeForUpdate(ctx context.Context, id string) (userID, points string, err error) {
	err = r.q.QueryRow(ctx, `SELECT user_id::text,points::text FROM public.recharges WHERE id=$1 AND source='manual_recharge' FOR UPDATE`, id).Scan(&userID, &points)
	return
}

func (r writeRepository) hasReversal(ctx context.Context, rechargeID string) (bool, error) {
	var exists bool
	err := r.q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.recharge_reversals WHERE recharge_id=$1)`, rechargeID).Scan(&exists)
	return exists, err
}

func (r writeRepository) walletForReversal(ctx context.Context, userID string) (available, reserved string, err error) {
	err = r.q.QueryRow(ctx, `SELECT available_points::text,reserved_points::text FROM public.wallets WHERE user_id=$1 FOR UPDATE`, userID).Scan(&available, &reserved)
	return
}

func (r writeRepository) insertReversal(ctx context.Context, id, rechargeID, operatorID, reason, recovered, unrecovered, key string) error {
	_, err := r.q.Exec(ctx, `INSERT INTO public.recharge_reversals(id,recharge_id,operator_id,reason,recovered_points,unrecovered_points,idempotency_key)
	VALUES($1,$2,$3,$4,$5,$6,$7)`, id, rechargeID, operatorID, reason, recovered, unrecovered, key)
	return err
}

func (r writeRepository) insertReversalLedger(ctx context.Context, id, userID, reversalID, delta, available, reserved string) error {
	_, err := r.q.Exec(ctx, `INSERT INTO public.wallet_ledger(id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after,description)
	VALUES($1,$2,'recharge_reversal',$3,$4,0,$5,$6,'人工误充冲正；未追回差额不追扣')`, id, userID, reversalID, delta, available, reserved)
	return err
}
