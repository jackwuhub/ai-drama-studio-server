package activation

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

func (r writeRepository) insertPointCode(ctx context.Context, id string, hash, sealed []byte, points string, d Duration, operator string, now, expiry time.Time) (bool, error) {
	tag, err := r.tx.Exec(ctx, `INSERT INTO public.point_redemption_codes(id,code_hash,code_ciphertext,points,duration_option,created_by,created_at,expires_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(code_hash) DO NOTHING`, id, hash, sealed, points, string(d), operator, now, expiry)
	return tag.RowsAffected() == 1, err
}
func (r writeRepository) lockPointCode(ctx context.Context, hash []byte) (id, amount string, used *time.Time, expiry time.Time, err error) {
	err = r.tx.QueryRow(ctx, `SELECT id::text,points::text,redeemed_at,expires_at FROM public.point_redemption_codes WHERE code_hash=$1 FOR UPDATE`, hash).Scan(&id, &amount, &used, &expiry)
	return
}
func (r writeRepository) pointWallet(ctx context.Context, user string) (available, reserved string, err error) {
	_, err = r.tx.Exec(ctx, `INSERT INTO public.wallets(user_id) VALUES($1) ON CONFLICT(user_id) DO NOTHING`, user)
	if err != nil {
		return
	}
	err = r.tx.QueryRow(ctx, `SELECT available_points::text,reserved_points::text FROM public.wallets WHERE user_id=$1 FOR UPDATE`, user).Scan(&available, &reserved)
	return
}
func (r writeRepository) creditPointCode(ctx context.Context, id, ledgerID, codeID, user, points, available, reserved string, now time.Time) error {
	_, err := r.tx.Exec(ctx, `INSERT INTO public.recharges(id,user_id,points,reference_amount,source,reason,idempotency_key,point_code_id,external_reference)
 VALUES($1::uuid,$2::uuid,$3,0,'point_code_recharge','充值码兑换',($1::uuid)::text,$4::uuid,($4::uuid)::text)`, id, user, points, codeID)
	if err != nil {
		return err
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.wallets SET available_points=$2,version=version+1,updated_at=clock_timestamp() WHERE user_id=$1`, user, available)
	if err != nil {
		return err
	}
	_, err = r.tx.Exec(ctx, `INSERT INTO public.wallet_ledger(id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after,description)
 VALUES($1,$2,'point_code_recharge',$3,$4,0,$5,$6,'充值码兑换')`, ledgerID, user, id, points, available, reserved)
	if err != nil {
		return err
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.point_redemption_codes SET redeemed_user_id=$2,redeemed_at=$3 WHERE id=$1`, codeID, user, now)
	return err
}

type pointCodeRow struct {
	PointCode
	sealed []byte
}

func (r readRepository) visitPointCodes(ctx context.Context, status string, created *time.Time, id string, limit int, emit func(pointCodeRow) error) error {
	var cursorID any
	if id != "" {
		cursorID = id
	}
	rows, err := r.q.Query(ctx, `SELECT c.id::text,c.code_ciphertext,c.points::text,c.duration_option,c.created_at,c.expires_at,
 c.redeemed_user_id::text,u.account,c.redeemed_at FROM public.point_redemption_codes c
 LEFT JOIN public.users u ON u.id=c.redeemed_user_id
 WHERE ($1='all' OR ($1='unused' AND c.redeemed_at IS NULL) OR ($1='redeemed' AND c.redeemed_at IS NOT NULL))
 AND ($2::timestamptz IS NULL OR (c.created_at,c.id)<($2,$3::uuid))
 ORDER BY c.created_at DESC,c.id DESC LIMIT $4`, status, created, cursorID, limit)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var row pointCodeRow
		if err = rows.Scan(&row.ID, &row.sealed, &row.Points, &row.Duration, &row.CreatedAt, &row.ExpiresAt, &row.RedeemedUserID, &row.RedeemedUsername, &row.RedeemedAt); err != nil {
			return err
		}
		if err = emit(row); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (r writeRepository) finishPointCreation(ctx context.Context, operator, operation, key, id string) (int64, error) {
	tag, err := r.tx.Exec(ctx, `UPDATE public.idempotency_requests SET status='succeeded',resource_type='point_code',resource_id=$4,
 response_status=201,completed_at=clock_timestamp() WHERE actor_type='operator' AND actor_id=$1 AND operation=$2
 AND idempotency_key=$3 AND status='processing'`, operator, operation, key, id)
	return tag.RowsAffected(), err
}

type pointCodeLookup struct {
	q interface {
		QueryRow(context.Context, string, ...any) pgx.Row
	}
}

func (r pointCodeLookup) ciphertext(ctx context.Context, id string) ([]byte, error) {
	var sealed []byte
	err := r.q.QueryRow(ctx, `SELECT code_ciphertext FROM public.point_redemption_codes WHERE id=$1`, id).Scan(&sealed)
	return sealed, err
}
