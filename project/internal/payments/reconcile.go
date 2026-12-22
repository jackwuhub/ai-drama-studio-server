package payments

import (
	"context"
	"log/slog"
	"time"
)

// RunReconciliation runs inside the API process. The storage claim window
// coordinates replicas; the remote calls do not hold a database transaction.
func (s *Service) RunReconciliation(ctx context.Context, log *slog.Logger) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.reconcile(ctx, log)
		}
	}
}

func (s *Service) reconcile(ctx context.Context, log *slog.Logger) {
	orders, err := s.Store.ClaimOrders(ctx, 4)
	if err != nil {
		log.Warn("payment reconciliation claim failed", "kind", "order")
	}
	for _, order := range orders {
		if ctx.Err() != nil {
			return
		}
		callCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		if order.CodeURL == "" && order.ExpiresAt.After(time.Now()) {
			_, err = s.ensureNative(callCtx, order)
		} else {
			_, err = s.refreshOrder(callCtx, order)
		}
		cancel()
		if err != nil {
			log.Warn("payment order remains unconfirmed", "order_id", order.ID)
		}
	}
	if ctx.Err() != nil {
		return
	}
	refunds, err := s.Store.ClaimRefunds(ctx, 4)
	if err != nil {
		log.Warn("payment reconciliation claim failed", "kind", "refund")
	}
	for _, refund := range refunds {
		if ctx.Err() != nil {
			return
		}
		callCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		_, err = s.refreshRefund(callCtx, refund)
		cancel()
		if err != nil {
			log.Warn("payment refund remains unconfirmed", "refund_id", refund.ID)
		}
	}
}
