package storage

import (
	"context"
	"strconv"

	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

func wholePoints(n int64) (wallet.Amount, error) { return wallet.ParseAmount(strconv.FormatInt(n, 10)) }

// Payment, refund, and generation all lock the same wallet projection row.
// Payment refund holds belong to payment_refunds; generation reservation rows
// remain isolated. Both use the existing append-only wallet ledger.
func lockWallet(ctx context.Context, tx pgx.Tx, userID string, initialize bool) (available, reserved wallet.Amount, err error) {
	if initialize {
		if _, err = tx.Exec(ctx, `INSERT INTO public.wallets(user_id) VALUES($1) ON CONFLICT(user_id) DO NOTHING`, userID); err != nil {
			return
		}
	}
	var a, b string
	err = tx.QueryRow(ctx, `SELECT available_points::text,reserved_points::text FROM public.wallets WHERE user_id=$1 FOR UPDATE`, userID).Scan(&a, &b)
	if err != nil {
		return
	}
	available, err = wallet.ParseAmount(a)
	if err != nil {
		return
	}
	reserved, err = wallet.ParseAmount(b)
	return
}

func postWallet(ctx context.Context, tx pgx.Tx, userID, source, entry string, available, reserved, deltaAvailable, deltaReserved wallet.Amount) error {
	newAvailable, err := available.Add(deltaAvailable)
	if err != nil {
		return err
	}
	newReserved, err := reserved.Add(deltaReserved)
	if err != nil {
		return err
	}
	if newReserved.Sign() < 0 {
		return ErrConflict
	}
	if deltaAvailable.Sign() < 0 && newAvailable.Sign() < 0 {
		return ErrInsufficientPoints
	}
	if _, err := tx.Exec(ctx, `UPDATE public.wallets SET available_points=$2::text::numeric,reserved_points=$3::text::numeric,
	version=version+1,updated_at=clock_timestamp() WHERE user_id=$1`, userID, newAvailable.String(), newReserved.String()); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO public.wallet_ledger(id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after)
	VALUES(gen_random_uuid(),$1,$2,$3,$4::text::numeric,$5::text::numeric,$6::text::numeric,$7::text::numeric)`,
		userID, entry, source, deltaAvailable.String(), deltaReserved.String(), newAvailable.String(), newReserved.String())
	return err
}
