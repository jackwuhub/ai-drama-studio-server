package wallet

import (
	"context"
	"errors"
	"reflect"

	"github.com/jackc/pgx/v5"
)

// reservationRepository contains only transaction-bound SQL. It never owns or
// commits the transaction; its caller controls the transaction boundary.
type reservationRepository struct{ tx pgx.Tx }

func validReservationTx(tx pgx.Tx) bool {
	if tx == nil {
		return false
	}
	v := reflect.ValueOf(tx)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return !v.IsNil()
	default:
		return true
	}
}

func (r reservationRepository) lockWallet(ctx context.Context, userID string, initialize bool) (Amount, Amount, error) {
	if initialize {
		// FK ensures the user exists; newly registered users need no initial top-up.
		if _, err := r.tx.Exec(ctx, `INSERT INTO public.wallets(user_id) VALUES($1) ON CONFLICT(user_id) DO NOTHING`, userID); err != nil {
			return Amount{}, Amount{}, err
		}
	}
	var availableText, reservedText string
	err := r.tx.QueryRow(ctx, `SELECT available_points::text,reserved_points::text FROM public.wallets WHERE user_id=$1 FOR UPDATE`, userID).Scan(&availableText, &reservedText)
	if errors.Is(err, pgx.ErrNoRows) {
		return Amount{}, Amount{}, ErrNotFound
	}
	if err != nil {
		return Amount{}, Amount{}, err
	}
	available, err := ParseAmount(availableText)
	if err != nil {
		return Amount{}, Amount{}, err
	}
	reserved, err := ParseAmount(reservedText)
	return available, reserved, err
}

func (r reservationRepository) lockReservationForReserve(ctx context.Context, id string) pgx.Row {
	return r.tx.QueryRow(ctx, `SELECT user_id::text,COALESCE(api_key_id::text,''),COALESCE(quote_id::text,''),amount::text,status FROM public.wallet_reservations WHERE id=$1 FOR UPDATE`, id)
}

func (r reservationRepository) lockReservationForFinalize(ctx context.Context, id string) pgx.Row {
	return r.tx.QueryRow(ctx, `SELECT user_id::text,COALESCE(api_key_id::text,''),amount::text,status,COALESCE(settlement_key,''),settled_amount::text FROM public.wallet_reservations WHERE id=$1 FOR UPDATE`, id)
}

func (r reservationRepository) insertReservation(ctx context.Context, id, userID, keyID, quoteID string, amount Amount) error {
	_, err := r.tx.Exec(ctx, `INSERT INTO public.wallet_reservations(id,user_id,api_key_id,quote_id,amount,status) VALUES($1,$2,NULLIF($3,'')::uuid,NULLIF($4,'')::uuid,$5,'reserved')`, id, userID, keyID, quoteID, amount.String())
	return err
}

func (r reservationRepository) updateReservation(ctx context.Context, id, settlementKey, target string, charge Amount) error {
	if target == "settled" {
		_, err := r.tx.Exec(ctx, `UPDATE public.wallet_reservations SET status='settled',settlement_key=$2,settled_amount=$3,settled_at=clock_timestamp() WHERE id=$1`, id, settlementKey, charge.String())
		return err
	}
	_, err := r.tx.Exec(ctx, `UPDATE public.wallet_reservations SET status='released',settlement_key=$2,released_at=clock_timestamp() WHERE id=$1`, id, settlementKey)
	return err
}

func (r reservationRepository) postWallet(ctx context.Context, userID string, available, reserved Amount, entry, source string, deltaAvailable, deltaReserved Amount) error {
	if _, err := r.tx.Exec(ctx, `UPDATE public.wallets SET available_points=$2,reserved_points=$3,version=version+1,updated_at=clock_timestamp() WHERE user_id=$1`, userID, available.String(), reserved.String()); err != nil {
		return err
	}
	id, err := newUUID()
	if err != nil {
		return err
	}
	_, err = r.tx.Exec(ctx, `INSERT INTO public.wallet_ledger(id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after,description) VALUES($1,$2,$3,$4,$5,$6,$7,$8,'创作积分预占/结算状态变更')`, id, userID, entry, source, deltaAvailable.String(), deltaReserved.String(), available.String(), reserved.String())
	return err
}
