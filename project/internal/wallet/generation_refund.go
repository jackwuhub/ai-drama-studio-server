package wallet

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// RefundGenerationTx adds a credit for an already-settled job without changing
// reservations. The caller owns the job transition and must roll back on error.
func RefundGenerationTx(ctx context.Context, tx pgx.Tx, userID, adjustmentID string, refund Amount, restoreKey func() error) error {
	if !validReservationTx(tx) || !validUUID(userID) || !validUUID(adjustmentID) || refund.Sign() <= 0 {
		return ErrInput
	}
	repo := reservationRepository{tx: tx}
	available, reserved, err := repo.lockWallet(ctx, userID, false)
	if err != nil {
		return err
	}
	available, err = available.Add(refund)
	if err != nil {
		return err
	}
	if restoreKey != nil {
		if err := restoreKey(); err != nil {
			return err
		}
	}
	return repo.postWallet(ctx, userID, available, reserved, "generation_refund", adjustmentID, refund, Amount{})
}
