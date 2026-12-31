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
	refreshLockID = int64(0x4f50535354415453)
)

type statsDB interface {
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type Service struct {
	notificationObserver func(NotificationSnapshot)
	db                   statsDB
	liveChannel          string
	liveMu               sync.RWMutex
	liveQueue            *Queue
	liveSampled          time.Time
	liveFailed           bool
	livePending          chan struct{}
	liveAttempt          time.Time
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

// LiveQueueOnDemand coalesces concurrent requests and caches both successful
// and failed attempts for five seconds. No database work runs without readers.
func (s *Service) LiveQueueOnDemand(ctx context.Context) QueueSnapshot {
	if ctx.Err() != nil {
		return s.LiveQueue()
	}
	s.liveMu.Lock()
	if !s.liveAttempt.IsZero() && time.Since(s.liveAttempt) < liveInterval {
		s.liveMu.Unlock()
		return s.LiveQueue()
	}
	if pending := s.livePending; pending != nil {
		s.liveMu.Unlock()
		select {
		case <-pending:
		case <-ctx.Done():
		}
		return s.LiveQueue()
	}
	pending := make(chan struct{})
	s.livePending = pending
	s.liveMu.Unlock()
	stamp := time.Now().UTC()
	work, cancel := context.WithTimeout(ctx, liveTimeout)
	queue, err := s.ReadQueue(work)
	cancel()
	if ctx.Err() == nil {
		s.recordLiveQueue(queue, stamp, err)
	}
	s.liveMu.Lock()
	if ctx.Err() == nil {
		s.liveAttempt = time.Now()
	}
	s.livePending = nil
	close(pending)
	s.liveMu.Unlock()
	if err != nil && ctx.Err() == nil {
		var pgErr *pgconn.PgError
		sqlState := ""
		if errors.As(err, &pgErr) {
			sqlState = pgErr.Code
		}
		slog.WarnContext(ctx, "live generation snapshot refresh failed", "timeout", errors.Is(err, context.DeadlineExceeded), "sqlstate", sqlState)
	}
	return s.LiveQueue()
}

func New(pool *pgxpool.Pool) *Service { return &Service{db: pool} }

// WithLiveChannel returns a service with an independent live snapshot for the
// configured direct-generation channel. History still includes all channels.
func (s *Service) WithLiveChannel(scope string) *Service {
	return &Service{db: s.db, liveChannel: scope}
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
	result.Queue = s.LiveQueueOnDemand(ctx).Queue
	return result, nil
}
