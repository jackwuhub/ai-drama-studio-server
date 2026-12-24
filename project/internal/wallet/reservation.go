package wallet

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

var (
	ErrInsufficientPoints = errors.New("insufficient available points")
	ErrReservationState   = errors.New("reservation is already finalized or conflicts with request")
)

// KeyAccounting is implemented by adapting apikey.ReserveTx, SettleTx and
// ReleaseTx. apikey itself imports wallet.Amount, so importing apikey here would
// create a cycle. The adapter MUST use the supplied transaction, not a new one.
type KeyAccounting struct {
	Reserve func(context.Context, pgx.Tx, string, string, string, Amount) error
	Settle  func(context.Context, pgx.Tx, string, string, Amount, Amount) error
	Release func(context.Context, pgx.Tx, string, string, Amount) error
}

type ReservationService struct{ Key KeyAccounting }

// ReserveInput uses a caller-generated, stable reservation ID (normally the
// job's idempotent reservation ID). QuoteID and KeyID are empty when absent.
// The caller must authorize the user, membership, model and quote before this
// call; the Key adapter additionally checks Key status/limit/model atomically.
type ReserveInput struct {
	ID, UserID, KeyID, QuoteID, OfferingID string
	Points                                 string // external quote: at most six decimals, >= 0
}

type ReservationResult struct {
	ID, Status, Reserved, Charged, AvailableAfter, ReservedAfter string
	Replayed                                                     bool
}

// ReserveTx never commits. Caller must insert its generation_job and commit in
// the SAME transaction, then invoke the upstream service only after commit.
// Every operation locks wallet -> reservation -> API Key. Replaying an identical
// still-reserved ID has no second effect. OfferingID is not stored on the
// reservation: the caller must also check its immutable job/quote fingerprint
// before accepting replay. Zero-cost calls still append a ledger. Roll back the
// entire transaction after ANY error (including insufficient funds).
func (s ReservationService) ReserveTx(ctx context.Context, tx pgx.Tx, in ReserveInput) (ReservationResult, error) {
	var out ReservationResult
	amount, err := ParseAmount(in.Points)
	if err != nil || amount.Sign() < 0 || !validUUID(in.ID) || !validUUID(in.UserID) || !validUUID(in.OfferingID) || (in.KeyID != "" && (!validUUID(in.KeyID) || s.Key.Reserve == nil)) || (in.QuoteID != "" && !validUUID(in.QuoteID)) || !validReservationTx(tx) {
		return out, ErrInput
	}
	repo := reservationRepository{tx: tx}
	available, reserved, err := repo.lockWallet(ctx, in.UserID, true)
	if err != nil {
		return out, err
	}
	var owner, key, quote, original, status string
	err = repo.lockReservationForReserve(ctx, in.ID).Scan(&owner, &key, &quote, &original, &status)
	if err == nil {
		if owner != in.UserID || key != in.KeyID || quote != in.QuoteID || original != amount.String() || status != "reserved" {
			return out, ErrReservationState
		}
		return ReservationResult{ID: in.ID, Status: status, Reserved: original, AvailableAfter: available.String(), ReservedAfter: reserved.String(), Replayed: true}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if available.Sign() <= 0 || available.Cmp(amount) < 0 {
		return out, ErrInsufficientPoints
	}
	after, err := available.Add(amount.Neg())
	if err != nil {
		return out, err
	}
	reservedAfter, err := reserved.Add(amount)
	if err != nil {
		return out, err
	}
	if in.KeyID != "" {
		if err = s.Key.Reserve(ctx, tx, in.UserID, in.KeyID, in.OfferingID, amount); err != nil {
			return out, err
		}
	}
	if err = repo.insertReservation(ctx, in.ID, in.UserID, in.KeyID, in.QuoteID, amount); err != nil {
		return out, err
	}
	if err = repo.postWallet(ctx, in.UserID, after, reservedAfter, "generation_reserve", in.ID, amount.Neg(), amount); err != nil {
		return out, err
	}
	return ReservationResult{ID: in.ID, Status: "reserved", Reserved: amount.String(), AvailableAfter: after.String(), ReservedAfter: reservedAfter.String()}, nil
}

// ChargePostpayTx posts a verified charge against a locked postpay job. The
// caller owns the job transition and must roll back after unexpected errors.
// chargeKey, when present, must atomically charge the Key in the same tx or
// return without mutation when its limit is insufficient.
func ChargePostpayTx(ctx context.Context, tx pgx.Tx, userID, jobID string, charge Amount, chargeKey func() error) error {
	if !validReservationTx(tx) || !validUUID(userID) || !validUUID(jobID) || charge.Sign() < 0 {
		return ErrInput
	}
	repo := reservationRepository{tx: tx}
	available, reserved, err := repo.lockWallet(ctx, userID, true)
	if err != nil {
		return err
	}
	if available.Cmp(charge) < 0 {
		return ErrInsufficientPoints
	}
	after, err := available.Add(charge.Neg())
	if err != nil {
		return err
	}
	if chargeKey != nil {
		if err := chargeKey(); err != nil {
			return err
		}
	}
	return repo.postWallet(ctx, userID, after, reserved, "generation_charge", jobID, charge.Neg(), Amount{})
}

// HoldPostpayTx moves the quoted estimate into reserved points for a new job.
// The caller owns the job transition and rolls back on error.
func HoldPostpayTx(ctx context.Context, tx pgx.Tx, userID, jobID string, hold Amount) error {
	return postHeldPoints(ctx, tx, userID, jobID, "generation_reserve", hold.Neg(), hold, nil, false)
}

// ResizeProvisionalPostpayTx adjusts an existing job's estimate once without
// posting any consumption. Its caller locks the job and persists the new hold
// in this transaction. A higher estimate cannot incur wallet debt.
func ResizeProvisionalPostpayTx(ctx context.Context, tx pgx.Tx, userID, jobID string, held, estimate Amount) error {
	if held.Sign() < 0 || estimate.Sign() < 0 {
		return ErrInput
	}
	delta, err := estimate.Add(held.Neg())
	if err != nil || delta.Sign() == 0 {
		return err
	}
	return postHeldPoints(ctx, tx, userID, jobID, "generation_provisional_hold", delta.Neg(), delta, nil, true)
}

// SettleHeldPostpayTx consumes the actual charge and returns the estimate to
// available points in the same ledger entry. The actual charge can incur debt.
func SettleHeldPostpayTx(ctx context.Context, tx pgx.Tx, userID, jobID string, hold, charge Amount, chargeKey func() error) error {
	return settleHeldPostpay(ctx, tx, userID, jobID, hold, charge, chargeKey, false)
}

// SettleHeldPostpayStrictTx consumes reserved points and requires available
// funds for any shortfall. This preserves the no-new-debt rule for legacy
// per-unit billing while allowing a charge fully covered by its own hold.
func SettleHeldPostpayStrictTx(ctx context.Context, tx pgx.Tx, userID, jobID string, hold, charge Amount, chargeKey func() error) error {
	return settleHeldPostpay(ctx, tx, userID, jobID, hold, charge, chargeKey, true)
}

func settleHeldPostpay(ctx context.Context, tx pgx.Tx, userID, jobID string, hold, charge Amount, chargeKey func() error, requireAvailableForShortfall bool) error {
	if hold.Sign() < 0 || charge.Sign() < 0 {
		return ErrInput
	}
	delta, err := hold.Add(charge.Neg())
	if err != nil {
		return err
	}
	return postHeldPoints(ctx, tx, userID, jobID, "generation_charge", delta, hold.Neg(), chargeKey, requireAvailableForShortfall)
}

// ReleasePostpayTx returns an estimate after a definitive job failure.
func ReleasePostpayTx(ctx context.Context, tx pgx.Tx, userID, jobID string, hold Amount) error {
	if hold.Sign() == 0 {
		return nil
	}
	if hold.Sign() < 0 {
		return ErrInput
	}
	return postHeldPoints(ctx, tx, userID, jobID, "generation_release", hold, hold.Neg(), nil, false)
}

func postHeldPoints(ctx context.Context, tx pgx.Tx, userID, jobID, entry string, availableDelta, reservedDelta Amount, chargeKey func() error, requireAvailableForShortfall bool) error {
	if !validReservationTx(tx) || !validUUID(userID) || !validUUID(jobID) {
		return ErrInput
	}
	repo := reservationRepository{tx: tx}
	available, reserved, err := repo.lockWallet(ctx, userID, true)
	if err != nil {
		return err
	}
	if entry == "generation_reserve" {
		if reservedDelta.Sign() < 0 {
			return ErrInput
		}
		if available.Sign() <= 0 || available.Cmp(reservedDelta) < 0 {
			return ErrInsufficientPoints
		}
		if reservedDelta.Sign() == 0 {
			return nil
		}
	}
	if requireAvailableForShortfall && availableDelta.Sign() < 0 && available.Cmp(availableDelta.Neg()) < 0 {
		return ErrInsufficientPoints
	}
	available, err = available.Add(availableDelta)
	if err != nil {
		return err
	}
	reserved, err = reserved.Add(reservedDelta)
	if err != nil {
		return err
	}
	if reserved.Sign() < 0 {
		return ErrAmount
	}
	if chargeKey != nil {
		if err := chargeKey(); err != nil {
			return err
		}
	}
	return repo.postWallet(ctx, userID, available, reserved, entry, jobID, availableDelta, reservedDelta)
}

// SettleInput accepts only a trusted upstream usage/consumption-derived decimal,
// NOT a client-supplied amount or a guessed value after a stream interruption.
// Intermediate price arithmetic retains full precision; truncation toward zero
// occurs exactly once here. SettlementKey is stable across retries and unique.
type SettleInput struct {
	ID, UserID, SettlementKey, TrustedCalculatedPoints string
}

func (s ReservationService) SettleTx(ctx context.Context, tx pgx.Tx, in SettleInput) (ReservationResult, error) {
	if !validUUID(in.ID) || !validUUID(in.UserID) || !validText(in.SettlementKey, 128) || !validReservationTx(tx) {
		return ReservationResult{}, ErrInput
	}
	charged, err := TruncateCalculatedAmount(in.TrustedCalculatedPoints)
	if err != nil || charged.Sign() < 0 {
		return ReservationResult{}, ErrInput
	}
	return s.finalize(ctx, tx, in.ID, in.UserID, in.SettlementKey, "settled", charged)
}

// ReleaseTx is only for unequivocal upstream failure with no deliverable result.
// Unknown submission or partial output must await a separately approved policy.
func (s ReservationService) ReleaseTx(ctx context.Context, tx pgx.Tx, id, userID, settlementKey string) (ReservationResult, error) {
	if !validUUID(id) || !validUUID(userID) || !validText(settlementKey, 128) || !validReservationTx(tx) {
		return ReservationResult{}, ErrInput
	}
	return s.finalize(ctx, tx, id, userID, settlementKey, "released", Amount{})
}

func (s ReservationService) finalize(ctx context.Context, tx pgx.Tx, id, userID, settlementKey, target string, charge Amount) (ReservationResult, error) {
	var out ReservationResult
	repo := reservationRepository{tx: tx}
	available, reserved, err := repo.lockWallet(ctx, userID, false)
	if err != nil {
		return out, err
	}
	var owner, keyID, original, status, previousKey string
	var priorCharge *string
	err = repo.lockReservationForFinalize(ctx, id).Scan(&owner, &keyID, &original, &status, &previousKey, &priorCharge)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, err
	}
	if owner != userID {
		return out, ErrNotFound
	}
	originalAmount, err := ParseAmount(original)
	if err != nil {
		return out, err
	}
	if status != "reserved" {
		if status != target || previousKey != settlementKey || (target == "settled" && (priorCharge == nil || *priorCharge != charge.String())) {
			return out, ErrReservationState
		}
		return ReservationResult{ID: id, Status: status, Reserved: original, Charged: charge.String(), AvailableAfter: available.String(), ReservedAfter: reserved.String(), Replayed: true}, nil
	}
	if charge.Cmp(originalAmount) > 0 || reserved.Cmp(originalAmount) < 0 {
		return out, ErrReservationState
	}
	refund, err := originalAmount.Add(charge.Neg())
	if err != nil {
		return out, err
	}
	after, err := available.Add(refund)
	if err != nil {
		return out, err
	}
	reservedAfter, err := reserved.Add(originalAmount.Neg())
	if err != nil {
		return out, err
	}
	if keyID != "" {
		if target == "settled" {
			if s.Key.Settle == nil {
				return out, ErrInput
			}
			err = s.Key.Settle(ctx, tx, userID, keyID, originalAmount, charge)
		} else {
			if s.Key.Release == nil {
				return out, ErrInput
			}
			err = s.Key.Release(ctx, tx, userID, keyID, originalAmount)
		}
		if err != nil {
			return out, err
		}
	}
	if err = repo.updateReservation(ctx, id, settlementKey, target, charge); err != nil {
		return out, err
	}
	entry := "generation_charge"
	if target == "released" {
		entry = "generation_release"
	}
	if err = repo.postWallet(ctx, userID, after, reservedAfter, entry, id, refund, originalAmount.Neg()); err != nil {
		return out, err
	}
	return ReservationResult{ID: id, Status: target, Reserved: original, Charged: charge.String(), AvailableAfter: after.String(), ReservedAfter: reservedAfter.String()}, nil
}
