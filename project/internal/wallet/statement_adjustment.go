package wallet

import "github.com/jackc/pgx/v5"
import "context"

// AdjustGenerationStatementTx posts a verified difference against an existing
// generation charge. The caller locks the job and inserts the unique evidence
// record in the same transaction. Positive points debit the wallet.
func AdjustGenerationStatementTx(ctx context.Context, tx pgx.Tx, userID, adjustmentID string, points Amount, adjustKey func() error) error {
	if !validReservationTx(tx) || !validUUID(userID) || !validUUID(adjustmentID) {
		return ErrInput
	}
	repo := reservationRepository{tx: tx}
	available, reserved, err := repo.lockWallet(ctx, userID, false)
	if err != nil {
		return err
	}
	if points.Sign() > 0 && available.Cmp(points) < 0 {
		return ErrInsufficientPoints
	}
	available, err = available.Add(points.Neg())
	if err != nil {
		return err
	}
	if adjustKey != nil {
		if err := adjustKey(); err != nil {
			return err
		}
	}
	return repo.postWallet(ctx, userID, available, reserved, "generation_statement_adjustment", adjustmentID, points.Neg(), Amount{})
}
