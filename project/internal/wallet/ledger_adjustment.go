package wallet

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// PostLedgerAdjustmentTx posts an independently verified signed change to an
// original settlement. Positive means additional consumption; negative means
// a credit. It leaves reservations unchanged and may create wallet debt.
// The caller serializes by user/job and owns the evidence record and tx.
func PostLedgerAdjustmentTx(ctx context.Context, tx pgx.Tx, userID, adjustmentID string, delta Amount, adjustKey func() error) error {
	if !validReservationTx(tx) || !validUUID(userID) || !validUUID(adjustmentID) || delta.Sign() == 0 {
		return ErrInput
	}
	repo := reservationRepository{tx: tx}
	available, reserved, err := repo.lockWallet(ctx, userID, false)
	if err != nil {
		return err
	}
	available, err = available.Add(delta.Neg())
	if err != nil {
		return err
	}
	if adjustKey != nil {
		if err := adjustKey(); err != nil {
			return err
		}
	}
	return repo.postWallet(ctx, userID, available, reserved, "generation_ledger_adjustment", adjustmentID, delta.Neg(), Amount{})
}

// EffectiveGenerationChargeSQL reads only the verified projection (including
// a confirmed zero), with the immutable original as fallback for older schemas.
// Generation jobs must be aliased as j at call sites.
const EffectiveGenerationChargeSQL = `COALESCE((to_jsonb(j)->>'settled_ledger_effective_points')::numeric,j.charged_points)`

// UpstreamBillVerifiedSQL is a detail-only projection. Neither a scheduling
// claim, an original matched status, nor evidence failure means reviewed.
const UpstreamBillVerifiedSQL = `(to_jsonb(j)->>'settled_ledger_effective_points' IS NOT NULL)`
