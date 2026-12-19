package apikey

import (
	"context"

	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

// RefundChargeTx restores consumed quota for a posted charge. Key status and
// expiry only affect admission, not outstanding accounting (including refunds).
// The caller already holds the corresponding job and wallet locks.
func RefundChargeTx(ctx context.Context, tx pgx.Tx, userID, keyID string, points wallet.Amount) error {
	if nilWriteQueryer(tx) || !validUUID(userID) || !validUUID(keyID) || points.Sign() <= 0 {
		return ErrInvalid
	}
	tag, err := tx.Exec(ctx, `UPDATE public.api_keys SET consumed_points=consumed_points-$3::text::numeric
		WHERE id=$1 AND user_id=$2 AND consumed_points >= $3::text::numeric`, keyID, userID, points.String())
	if err == nil && tag.RowsAffected() != 1 {
		return ErrLimit
	}
	return err
}
