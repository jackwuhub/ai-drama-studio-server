package opsstats

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

type Service struct {
	db          statsDB
	liveChannel string
	liveMu      sync.RWMutex
	liveQueue   *Queue
	liveSampled time.Time
	liveFailed  bool
}

const (
	liveInterval = 5 * time.Second
	liveTimeout  = 4 * time.Second
	liveMaxAge   = 15 * time.Second
)

// QueueSnapshot describes the last successful read. Queue is returned
// separately in the HTTP response for compatibility with existing clients.
type QueueSnapshot struct {
	Queue     *Queue     `json:"-"`
	SampledAt *time.Time `json:"sampled_at"`
	Stale     bool       `json:"stale"`
}

// LiveQueue never waits for a database query. A failed refresh preserves the
// last successful sample, including its original timestamp.
func (s *Service) LiveQueue() QueueSnapshot {
	s.liveMu.RLock()
	defer s.liveMu.RUnlock()
	if s.liveQueue == nil {
		return QueueSnapshot{Stale: true}
	}
	stamp := s.liveSampled
	return QueueSnapshot{Queue: s.liveQueue, SampledAt: &stamp,
		Stale: s.liveFailed || time.Since(stamp) > liveMaxAge}
}

func (s *Service) recordLiveQueue(queue Queue, stamp time.Time, err error) {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	s.liveFailed = err != nil
	if err == nil {
		s.liveQueue = &queue
		s.liveSampled = stamp
	}
}

// RunLive maintains one bounded, non-overlapping query per API process,
// independent of the number of open monitoring pages.
func (s *Service) RunLive(ctx context.Context) {
	ticker := time.NewTicker(liveInterval)
	defer ticker.Stop()
	failed := false
	for ctx.Err() == nil {
		stamp := time.Now().UTC()
		queryCtx, cancel := context.WithTimeout(ctx, liveTimeout)
		queue, err := s.ReadQueue(queryCtx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		s.recordLiveQueue(queue, stamp, err)
		if err != nil && !failed {
			var pgErr *pgconn.PgError
			sqlState := ""
			if errors.As(err, &pgErr) {
				sqlState = pgErr.Code
			}
			slog.WarnContext(ctx, "live generation snapshot refresh failed",
				"timeout", errors.Is(err, context.DeadlineExceeded), "sqlstate", sqlState)
		} else if err == nil && failed {
			slog.InfoContext(ctx, "live generation snapshot refresh recovered")
		}
		failed = err != nil
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func New(pool *pgxpool.Pool) *Service { return &Service{db: pool} }

// WithLiveChannel returns a service with an independent live snapshot for the
// configured direct-generation channel. History still includes all channels.
func (s *Service) WithLiveChannel(scope string) *Service {
	return &Service{db: s.db, liveChannel: scope}
}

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
