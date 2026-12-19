package wallet

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

var (
	ErrInput           = errors.New("invalid wallet request")
	ErrConflict        = errors.New("idempotency key reused with different parameters")
	ErrAlreadyReversed = errors.New("recharge already reversed")
	ErrNotFound        = errors.New("wallet resource not found or inactive")
)

// Service requires an authenticated operator ID from the caller. The caller must
// authorize admin access; this package independently verifies an active operator.
// Persistence is provided by the unexported PostgreSQL adapter.
type Service struct{ pool walletPool }

type walletPool interface {
	readQuerier
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}

func NewService(pool walletPool) Service { return Service{pool: pool} }

type Balance struct {
	Available string
	Reserved  string
	Version   int64
}

// GetBalance returns a zero balance for a registered user without a wallet row.
// Only expose this result after the caller authorizes ownership or operator access.
func (s Service) GetBalance(ctx context.Context, userID string) (Balance, error) {
	var out Balance
	if !validUUID(userID) || s.pool == nil {
		return out, ErrInput
	}
	out, err := (readRepository{q: s.pool}).balance(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Balance{}, ErrNotFound
	}
	return out, err
}

type RechargeRequest struct {
	OperatorID        string
	UserID            string
	ConfirmedUsername string // required for operator-initiated grants; rechecked under user row lock
	Points            string // external decimal, at most six fractional digits, strictly positive
	Reason            string
	ExternalReference string // informational only; never proof of actual cash payment
	IdempotencyKey    string
}
type RechargeResult struct {
	ID             string
	UserID         string
	Points         string
	AvailableAfter string
	Replayed       bool
}
type ReverseRequest struct {
	OperatorID     string
	RechargeID     string
	Reason         string
	IdempotencyKey string
}
type ReverseResult struct {
	ID                string
	RechargeID        string
	RecoveredPoints   string
	UnrecoveredPoints string
	AvailableAfter    string
	Replayed          bool
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
func validAccount(s string) bool {
	if len(s) < 3 || len(s) > 32 {
		return false
	}
	for _, c := range s {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}
func validText(s string, max int) bool {
	if s == "" || len(s) > max || strings.TrimSpace(s) != s {
		return false
	}
	for _, c := range s {
		if c < 32 || c == 127 {
			return false
		}
	}
	return true
}
func validOptionalText(s string, max int) bool {
	if len(s) > max {
		return false
	}
	for _, c := range s {
		if c < 32 || c == 127 {
			return false
		}
	}
	return true
}

func fingerprint(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// The recharge tables have a global unique idempotency_key; derive a stable
// storage key so independent operators may safely use the same client token.
func storageKey(operator, operation, key string) string {
	return fingerprint([]string{operator, operation, key})
}

// Recharge adds promotional/manual points only. reference_amount represents a
// 1:1 RMB *reference* and must never be reported as cash received.
func (s Service) Recharge(ctx context.Context, req RechargeRequest) (RechargeResult, error) {
	var out RechargeResult
	points, err := ParseAmount(req.Points)
	if err != nil || points.Sign() <= 0 || !validUUID(req.OperatorID) || !validUUID(req.UserID) || !validAccount(req.ConfirmedUsername) || !validText(req.Reason, 240) || !validText(req.IdempotencyKey, 128) || !validOptionalText(req.ExternalReference, 160) {
		return out, ErrInput
	}
	if s.pool == nil {
		return out, ErrInput
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	repo := writeRepository{q: tx}
	if err = repo.activeOperator(ctx, req.OperatorID); err != nil {
		return out, err
	}
	hash := fingerprint([]string{req.UserID, req.ConfirmedUsername, points.String(), req.Reason, req.ExternalReference})
	id, replay, err := repo.register(ctx, req.OperatorID, "wallet.manual_recharge", req.IdempotencyKey, hash, "")
	if err != nil {
		return out, err
	}
	if replay {
		err = repo.rechargeReplay(ctx, id, &out)
		if err != nil {
			return RechargeResult{}, err
		}
		out.Replayed = true
		return out, tx.Commit(ctx)
	}
	account, err := repo.activeUser(ctx, req.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, err
	}
	if account != strings.ToLower(req.ConfirmedUsername) {
		return out, ErrNotFound
	}
	// Concurrent account initialization is protected by the wallet primary key.
	if err = repo.ensureWallet(ctx, req.UserID); err != nil {
		return out, err
	}
	before, reserved, err := repo.walletForRecharge(ctx, req.UserID)
	if err != nil {
		return out, err
	}
	prior, err := ParseAmount(before)
	if err != nil {
		return out, err
	}
	after, err := prior.Add(points)
	if err != nil {
		return out, err
	}
	id, err = newUUID()
	if err != nil {
		return out, err
	}
	ledgerID, err := newUUID()
	if err != nil {
		return out, err
	}
	if err = repo.insertRecharge(ctx, id, req.UserID, req.OperatorID, points.String(), req.Reason, req.ExternalReference, storageKey(req.OperatorID, "wallet.manual_recharge", req.IdempotencyKey)); err != nil {
		return out, err
	}
	if err = repo.updateWallet(ctx, req.UserID, after.String()); err != nil {
		return out, err
	}
	if err = repo.insertRechargeLedger(ctx, ledgerID, req.UserID, id, points.String(), after.String(), reserved); err != nil {
		return out, err
	}
	if err = repo.completed(ctx, req.OperatorID, "wallet.manual_recharge", req.IdempotencyKey, "recharge", id); err != nil {
		return out, err
	}
	if err = tx.Commit(ctx); err != nil {
		return RechargeResult{}, err
	}
	return RechargeResult{ID: id, UserID: req.UserID, Points: points.String(), AvailableAfter: after.String()}, nil
}

// ReverseRecharge is one-shot. It recovers min(original points, currently
// available); the unrecovered remainder is final, never a future debt.
func (s Service) ReverseRecharge(ctx context.Context, req ReverseRequest) (ReverseResult, error) {
	var out ReverseResult
	if !validUUID(req.OperatorID) || !validUUID(req.RechargeID) || !validText(req.Reason, 240) || !validText(req.IdempotencyKey, 128) || s.pool == nil {
		return out, ErrInput
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	repo := writeRepository{q: tx}
	if err = repo.activeOperator(ctx, req.OperatorID); err != nil {
		return out, err
	}
	hash := fingerprint([]string{req.RechargeID, req.Reason})
	id, replay, err := repo.register(ctx, req.OperatorID, "wallet.recharge_reversal", req.IdempotencyKey, hash, "")
	if err != nil {
		return out, err
	}
	if replay {
		err = repo.reversalReplay(ctx, id, &out)
		if err != nil {
			return ReverseResult{}, err
		}
		out.Replayed = true
		return out, tx.Commit(ctx)
	}
	var userID, original string
	// Lock recharge before wallet, serializing competing reversal requests.
	userID, original, err = repo.rechargeForUpdate(ctx, req.RechargeID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return out, ErrNotFound
		}
		return out, err
	}
	already, err := repo.hasReversal(ctx, req.RechargeID)
	if err != nil {
		return out, err
	}
	if already {
		return out, ErrAlreadyReversed
	}
	available, reserved, err := repo.walletForReversal(ctx, userID)
	if err != nil {
		return out, err
	}
	current, err := ParseAmount(available)
	if err != nil {
		return out, err
	}
	charge, err := ParseAmount(original)
	if err != nil {
		return out, err
	}
	recovered, unrecovered, after, err := reversalAmounts(charge, current)
	if err != nil {
		return out, err
	}
	id, err = newUUID()
	if err != nil {
		return out, err
	}
	ledgerID, err := newUUID()
	if err != nil {
		return out, err
	}
	if err = repo.insertReversal(ctx, id, req.RechargeID, req.OperatorID, req.Reason, recovered.String(), unrecovered.String(), storageKey(req.OperatorID, "wallet.recharge_reversal", req.IdempotencyKey)); err != nil {
		return out, err
	}
	if err = repo.updateWallet(ctx, userID, after.String()); err != nil {
		return out, err
	}
	if err = repo.insertReversalLedger(ctx, ledgerID, userID, id, recovered.Neg().String(), after.String(), reserved); err != nil {
		return out, err
	}
	if err = repo.completed(ctx, req.OperatorID, "wallet.recharge_reversal", req.IdempotencyKey, "recharge_reversal", id); err != nil {
		return out, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ReverseResult{}, err
	}
	return ReverseResult{ID: id, RechargeID: req.RechargeID, RecoveredPoints: recovered.String(), UnrecoveredPoints: unrecovered.String(), AvailableAfter: after.String()}, nil
}

func reversalAmounts(charge, current Amount) (recovered, unrecovered, after Amount, err error) {
	if charge.Sign() <= 0 {
		err = ErrAmount
		return
	}
	recovered = charge
	if current.Sign() < 0 {
		recovered = Amount{}
	} else if current.Cmp(charge) < 0 {
		recovered = current
	}
	unrecovered, err = charge.Add(recovered.Neg())
	if err != nil {
		return
	}
	after, err = current.Add(recovered.Neg())
	return
}
