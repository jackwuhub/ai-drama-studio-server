package wallet

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// AdjustAcceptedXiaoxiaoStatementTx posts a verified difference against an
// existing Xiaoxiao charge. The caller locks the job and inserts the unique
// evidence in the same transaction. A positive difference can incur debt.
func AdjustAcceptedXiaoxiaoStatementTx(ctx context.Context, tx pgx.Tx, userID, adjustmentID string, points Amount, adjustKey func() error) error {
	return adjustAcceptedStatement(ctx, tx, userID, adjustmentID, "generation_statement_adjustment", points, adjustKey)
}

// AdjustAcceptedAICostStatementTx posts only the verified delta against a
// provisional charge, linked by the database to its immutable original bill.
func AdjustAcceptedAICostStatementTx(ctx context.Context, tx pgx.Tx, userID, adjustmentID string, points Amount, adjustKey func() error) error {
	return adjustAcceptedStatement(ctx, tx, userID, adjustmentID, "generation_aicost_adjustment", points, adjustKey)
}

func adjustAcceptedStatement(ctx context.Context, tx pgx.Tx, userID, adjustmentID, entry string, points Amount, adjustKey func() error) error {
	if !validReservationTx(tx) || !validUUID(userID) || !validUUID(adjustmentID) {
		return ErrInput
	}
	repo := reservationRepository{tx: tx}
	available, reserved, err := repo.lockWallet(ctx, userID, false)
	if err != nil {
		return err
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
	return repo.postWallet(ctx, userID, available, reserved, entry, adjustmentID, points.Neg(), Amount{})
}
