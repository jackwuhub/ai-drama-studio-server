package jobs

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

var ErrNotRefundable = errors.New("generation has no refundable settled charge")

type RefundResult struct {
	ID             string `json:"id"`
	RefundedPoints string `json:"refunded_points"`
	RefundAmount   string `json:"refund_amount"`
	Replayed       bool   `json:"replayed"`
}

// Refund returns the remaining posted charge, in full, once per generation.
// Operator identity is supplied by verified session middleware, never JSON.
func (s *Service) Refund(ctx context.Context, actor auth.Principal, jobID, reason string) (RefundResult, error) {
	if actor.Domain != auth.Operator || !validID(actor.ID) {
		return RefundResult{}, auth.ErrUnauthorized
	}
	reason = strings.TrimSpace(reason)
	if !s.Available() || !validID(jobID) || reason == "" || !utf8.ValidString(reason) ||
		utf8.RuneCountInString(reason) > 256 || strings.ContainsRune(reason, 0) {
		return RefundResult{}, ErrInvalid
	}
	jobID = strings.ToLower(jobID)
	var result RefundResult
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		var err error
		result, err = refundGeneration(ctx, tx, actor.ID, jobID, reason)
		return err
	})
	if err != nil {
		return RefundResult{}, err
	}
	return result, nil
}

func refundGeneration(ctx context.Context, tx pgx.Tx, operatorID, jobID, reason string) (RefundResult, error) {
	r := refundRepository{tx: tx}
	j, err := r.lockJob(ctx, jobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return RefundResult{}, ErrNotFound
	}
	if err != nil {
		return RefundResult{}, err
	}
	if !j.hasPostedCharge {
		return RefundResult{}, ErrNotRefundable
	}
	charged, err := wallet.ParseAmount(j.charged)
	if err != nil {
		return RefundResult{}, err
	}
	refunded, err := wallet.ParseAmount(j.refunded)
	if err != nil {
		return RefundResult{}, err
	}
	if refunded.Cmp(charged) > 0 {
		return RefundResult{}, ErrNotRefundable
	}
	remaining, err := charged.Add(refunded.Neg())
	if err != nil {
		return RefundResult{}, err
	}
	if remaining.Sign() == 0 {
		return RefundResult{ID: jobID, RefundedPoints: j.refunded, RefundAmount: remaining.String(), Replayed: true}, nil
	}
	// The audit event is the immutable source of this wallet credit. This also
	// allows a remaining balance to be refunded after an earlier partial credit.
	auditID, err := r.recordRefund(ctx, jobID, operatorID, reason, remaining)
	if err != nil {
		return RefundResult{}, err
	}
	var restoreKey func() error
	if j.keyID != "" {
		restoreKey = func() error { return apikey.RefundChargeTx(ctx, tx, j.userID, j.keyID, remaining) }
	}
	if err := wallet.RefundGenerationTx(ctx, tx, j.userID, auditID, remaining, restoreKey); err != nil {
		return RefundResult{}, err
	}
	if err := r.finishRefund(ctx, jobID, charged); err != nil {
		return RefundResult{}, err
	}
	return RefundResult{ID: jobID, RefundedPoints: charged.String(), RefundAmount: remaining.String()}, nil
}
