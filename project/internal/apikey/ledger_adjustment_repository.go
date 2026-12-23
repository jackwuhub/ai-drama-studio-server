package apikey

import (
	"context"

	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

// AdjustSettledLedgerTx updates the existing Key's real consumption, including
// paused/revoked Keys. The limit gates new work but does not cancel an existing
// verified liability. The caller owns user/job/wallet locks and the tx.
func AdjustSettledLedgerTx(ctx context.Context, tx pgx.Tx, userID, keyID string, delta wallet.Amount) error {
	if nilWriteQueryer(tx) || !validUUID(userID) || !validUUID(keyID) || delta.Sign() == 0 {
		return ErrInvalid
	}
	return (writeRepository{q: tx}).adjustSettledLedger(ctx, userID, keyID, delta.String())
}

func (r writeRepository) adjustSettledLedger(ctx context.Context, userID, keyID, delta string) error {
	tag, err := r.q.Exec(ctx, `UPDATE public.api_keys SET consumed_points=consumed_points+$3::text::numeric,
		settled_ledger_limit_overage=CASE WHEN points_limit IS NULL THEN 0 ELSE
		 GREATEST(0,consumed_points+reserved_points+$3::text::numeric-points_limit) END
		WHERE user_id=$1 AND id=$2 AND consumed_points+$3::text::numeric>=0`, userID, keyID, delta)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}
