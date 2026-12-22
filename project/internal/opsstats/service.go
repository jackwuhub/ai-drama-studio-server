package opsstats

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	timezone      = "Asia/Shanghai"
	defaultDays   = 7
	maxDays       = 90
	interval      = 30 * time.Minute
	refreshLockID = int64(0x4f50535354415453)
)

type statsDB interface {
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type Service struct{ db statsDB }

func New(pool *pgxpool.Pool) *Service { return &Service{db: pool} }

// Run refreshes immediately, then on wall-clock half-hour boundaries. Shanghai
// and UTC have the same half-hour boundaries. Cancellation also stops a refresh.
func (s *Service) Run(ctx context.Context) {
	for ctx.Err() == nil {
		refreshCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		err := s.Refresh(refreshCtx)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "operations statistics refresh failed", "error", err)
		}
		now := time.Now()
		timer := time.NewTimer(now.Truncate(interval).Add(interval).Sub(now))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// Refresh replaces the whole supported reporting window, not just the latest
// bucket: a later settlement or refund revises the original job's cohort. The
// source scans are time-bounded and indexed; monitor refresh duration as volume
// grows. Failure leaves the previous projection and its timestamp intact.
func (s *Service) Refresh(ctx context.Context) error {
	return s.refresh(ctx, nil)
}

func normalizeDays(days int) int {
	if days <= 0 {
		return defaultDays
	}
	return min(days, maxDays)
}

// ReadHistory returns the range-bound projection without reading the live queue.
func (s *Service) ReadHistory(ctx context.Context, days int) (Report, error) {
	return s.readHistory(ctx, days)
}

// Read returns a consistent projection and, independently, a live queue across
// all dates. A queue query failure leaves Queue nil without hiding history.
func (s *Service) Read(ctx context.Context, days int) (Report, error) {
	result, err := s.readHistory(ctx, days)
	if err != nil {
		return Report{}, err
	}
	queue, err := s.ReadQueue(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "operations queue unavailable", "error", err)
		return result, nil
	}
	result.Queue = &queue
	return result, nil
}
