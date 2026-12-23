// Package opsstats maintains and reads the operational reporting projection.
package opsstats

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

type Report struct {
	GeneratedAt   *time.Time    `json:"generated_at"`
	Days          int           `json:"days"`
	Timezone      string        `json:"timezone"`
	Trend         []Day         `json:"trend"`
	Models        []Model       `json:"models"`
	ModelRankings ModelRankings `json:"model_rankings"`
	Finance       FinanceTotals `json:"finance"`
	Queue         *Queue        `json:"queue"`
}

type Day struct {
	Date              string           `json:"date"`
	Jobs              int64            `json:"jobs"`
	Calls             int64            `json:"calls"`
	Succeeded         int64            `json:"succeeded"`
	Failed            int64            `json:"failed"`
	SubmitUnknown     int64            `json:"submit_unknown"`
	SettlementPending int64            `json:"settlement_pending"`
	ActiveUsers       int64            `json:"active_users"`
	CallsByType       map[string]int64 `json:"calls_by_type"`
	Finance
}

type ModelRankings struct {
	Calls     []Model `json:"calls"`
	Failed    []Model `json:"failed"`
	NetPoints []Model `json:"net_points"`
}

type Model struct {
	OfferingID string `json:"offering_id"`
	ModelName  string `json:"model_name"`
	Capability string `json:"capability"`
	Calls      int64  `json:"calls"`
	Jobs       int64  `json:"jobs"`
	Succeeded  int64  `json:"succeeded"`
	Failed     int64  `json:"failed"`
	NetPoints  string `json:"net_points"`
}

type FinanceTotals struct {
	NetPoints             string  `json:"net_points"`
	MatchedUpstreamUSD    *string `json:"matched_upstream_usd"`
	VerifiedDifferenceUSD *string `json:"verified_difference_usd"`
}

type Finance struct {
	FinanceTotals
	ChargedPoints    string   `json:"charged_points"`
	RefundedPoints   string   `json:"refunded_points"`
	MatchedPointsUSD *string  `json:"matched_points_usd"`
	CoverageRatio    *float64 `json:"coverage_ratio"`
}

type Queue struct {
	Reserved                     int64      `json:"reserved"`
	Submitting                   int64      `json:"submitting"`
	Queued                       int64      `json:"queued"`
	Running                      int64      `json:"running"`
	SubmitUnknown                int64      `json:"submit_unknown"`
	SettlementPending            int64      `json:"settlement_pending"`
	SubmitUnknownStale           int64      `json:"submit_unknown_stale"`
	SettlementPendingStale       int64      `json:"settlement_pending_stale"`
	OldestSubmitUnknownAt        *time.Time `json:"oldest_submit_unknown_at"`
	OldestSettlementPendingAt    *time.Time `json:"oldest_settlement_pending_at"`
	FlowSubmitUnknown            int64      `json:"flow_submit_unknown"`
	BillingAwaitingBill          int64      `json:"billing_awaiting_bill"`
	BillingAwaitingEvidence      int64      `json:"billing_awaiting_evidence"`
	BillingPending               int64      `json:"billing_pending"`
	DeliveryReview               int64      `json:"delivery_review"`
	SubmitTimeout24h             int64      `json:"submit_timeout_24h"`
	FlowBillingReady             int64      `json:"flow_billing_ready"`
	FlowSettling                 int64      `json:"flow_settling"`
	FlowSubmitting               int64      `json:"flow_submitting"`
	FlowRunning                  int64      `json:"flow_running"`
	FlowFailed                   int64      `json:"flow_failed"`
	FlowFailedFromSubmitting     int64      `json:"flow_failed_from_submitting"`
	FlowFailedFromRunning        int64      `json:"flow_failed_from_running"`
	FlowFailedFromUnknown        int64      `json:"flow_failed_from_submit_unknown"`
	CompletedUnsettled           int64      `json:"completed_unsettled"`
	BillingAwaitingBillStale     int64      `json:"billing_awaiting_bill_stale"`
	BillingMismatch              int64      `json:"billing_mismatch"`
	PlatformQueued               *int64     `json:"platform_queued,omitempty"`
	OldestPlatformQueuedAt       *time.Time `json:"oldest_platform_queued_at"`
	PlatformQueueSampledAt       *time.Time `json:"platform_queue_sampled_at,omitempty"`
	FlowFailedFromPlatformQueued *int64     `json:"flow_failed_from_platform_queued,omitempty"`
}

func (s *Service) refresh(ctx context.Context, asOf *time.Time) error {
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return fmt.Errorf("begin statistics refresh: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var acquired bool
	if err := tx.QueryRow(ctx, lockRefreshSQL, refreshLockID).Scan(&acquired); err != nil {
		return fmt.Errorf("lock statistics refresh: %w", err)
	}
	if !acquired {
		return nil // Another replica owns this refresh.
	}
	var stamp time.Time
	if err := tx.QueryRow(ctx, cutoffSQL, asOf).Scan(&stamp); err != nil {
		return fmt.Errorf("get statistics cutoff: %w", err)
	}
	for _, stmt := range []string{clearStatsSQL, clearModelsSQL, clearActiveUsersSQL} {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("reset statistics buckets: %w", err)
		}
	}
	// All projections are rebuilt in one SQL statement to share a source
	// snapshot. Never partially show the new generation in Read either.
	if _, err := tx.Exec(ctx, refreshSQL, stamp, maxDays); err != nil {
		return fmt.Errorf("rebuild statistics buckets: %w", err)
	}
	if _, err := tx.Exec(ctx, writeCutoffSQL, stamp); err != nil {
		return fmt.Errorf("record statistics cutoff: %w", err)
	}
	return tx.Commit(ctx)
}

// ReadQueue does not depend on the reporting migration or the aggregation job.
func (s *Service) ReadQueue(ctx context.Context) (Queue, error) {
	var q Queue
	dest := []any{&q.Reserved, &q.Submitting, &q.Queued, &q.Running, &q.SubmitUnknown, &q.SettlementPending,
		&q.SubmitUnknownStale, &q.SettlementPendingStale, &q.OldestSubmitUnknownAt, &q.OldestSettlementPendingAt, &q.FlowSubmitUnknown,
		&q.BillingAwaitingBill, &q.BillingAwaitingEvidence, &q.BillingPending, &q.DeliveryReview, &q.SubmitTimeout24h,
		&q.FlowBillingReady, &q.FlowSettling, &q.FlowSubmitting, &q.FlowRunning, &q.FlowFailed,
		&q.FlowFailedFromSubmitting, &q.FlowFailedFromRunning, &q.FlowFailedFromUnknown, &q.CompletedUnsettled,
		&q.BillingAwaitingBillStale, &q.BillingMismatch}
	var failed int64
	var platformQueueAvailable bool
	if err := s.db.QueryRow(ctx, `SELECT to_regclass('public.async_text_queue') IS NOT NULL`).Scan(&platformQueueAvailable); err != nil {
		return Queue{}, fmt.Errorf("check platform queue schema: %w", err)
	}
	if platformQueueAvailable {
		if err := s.db.QueryRow(ctx, platformQueueSQL).Scan(append(dest, &q.PlatformQueued, &q.OldestPlatformQueuedAt, &q.PlatformQueueSampledAt, &failed)...); err != nil {
			return Queue{}, fmt.Errorf("read current job queue: %w", err)
		}
		q.FlowFailedFromPlatformQueued = &failed
		q.FlowFailed += failed
		return q, nil
	}
	// During rollout the application can start before migration 102. Keep
	// existing counters available but do not report a synthetic platform zero.
	if err := s.db.QueryRow(ctx, queueSQL).Scan(dest...); err != nil {
		return Queue{}, fmt.Errorf("read current job queue: %w", err)
	}
	return q, nil
}

func (s *Service) readHistory(ctx context.Context, days int) (Report, error) {
	days = normalizeDays(days)
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Report{}, fmt.Errorf("begin read statistics: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	result := Report{Days: days, Timezone: timezone, Trend: make([]Day, 0, days),
		ModelRankings: ModelRankings{Calls: []Model{}, Failed: []Model{}, NetPoints: []Model{}}}
	if err := tx.QueryRow(ctx, readCutoffSQL).Scan(&result.GeneratedAt); err != nil {
		return Report{}, fmt.Errorf("read statistics cutoff: %w", err)
	}
	result.Trend, err = selectRows(ctx, tx, trendSQL, func(row pgx.CollectableRow) (Day, error) {
		var day Day
		dest := []any{&day.Date, &day.Jobs, &day.Calls, &day.Succeeded, &day.Failed, &day.SubmitUnknown, &day.SettlementPending,
			&day.ActiveUsers, &day.CallsByType}
		err := row.Scan(append(dest, day.Finance.scanDestinations()...)...)
		return day, err
	}, days, result.GeneratedAt)
	if err != nil {
		return Report{}, fmt.Errorf("read statistics trend: %w", err)
	}
	type rankedModel struct {
		Model
		metric string
	}
	models, err := selectRows(ctx, tx, modelsSQL, func(row pgx.CollectableRow) (rankedModel, error) {
		var m rankedModel
		err := row.Scan(&m.OfferingID, &m.ModelName, &m.Capability, &m.Calls, &m.Jobs, &m.Succeeded, &m.Failed, &m.NetPoints, &m.metric)
		return m, err
	}, days)
	if err != nil {
		return Report{}, fmt.Errorf("read statistics model ranking: %w", err)
	}
	for _, m := range models {
		switch m.metric {
		case "calls":
			result.ModelRankings.Calls = append(result.ModelRankings.Calls, m.Model)
		case "failed":
			result.ModelRankings.Failed = append(result.ModelRankings.Failed, m.Model)
		case "net_points":
			result.ModelRankings.NetPoints = append(result.ModelRankings.NetPoints, m.Model)
		}
	}
	result.Models = result.ModelRankings.Calls
	if err := tx.QueryRow(ctx, financeSQL, days).Scan(&result.Finance.NetPoints, &result.Finance.MatchedUpstreamUSD, &result.Finance.VerifiedDifferenceUSD); err != nil {
		return Report{}, fmt.Errorf("read statistics finance: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Report{}, err
	}
	return result, nil
}

func (f *Finance) scanDestinations() []any {
	return []any{&f.NetPoints, &f.MatchedUpstreamUSD, &f.VerifiedDifferenceUSD, &f.ChargedPoints, &f.RefundedPoints,
		&f.MatchedPointsUSD, &f.CoverageRatio}
}

func selectRows[T any](ctx context.Context, tx pgx.Tx, sql string, scan pgx.RowToFunc[T], args ...any) ([]T, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]T{}, rows, scan)
}
