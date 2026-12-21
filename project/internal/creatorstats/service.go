// Package creatorstats reports owner-scoped creator activity in Asia/Shanghai.
package creatorstats

import (
	"context"
	"errors"
	"log/slog"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const Timezone = "Asia/Shanghai"

const (
	retainDays   = 14 // 7 current calendar days incl. today, plus 7 previous days and a rollover buffer
	lateDays     = 2
	batchDays    = 3
	pollInterval = 30 * time.Second
	queryTimeout = 12 * time.Second
)

var (
	ErrInvalid     = errors.New("invalid creator statistics request")
	ErrKeyNotFound = errors.New("API key not found")
)

var reportingLocation = func() *time.Location {
	loc, err := time.LoadLocation(Timezone)
	if err != nil {
		panic(err) // zoneinfo is bundled via time/tzdata
	}
	return loc
}()

type Query struct {
	Window string // 24h or 7d (default)
	KeyID  string // empty, or an owned API key UUID, including revoked keys
}

type Report struct {
	Timezone   string      `json:"timezone"`
	Window     string      `json:"window"`
	AsOf       time.Time   `json:"as_of"`
	Series     []Series    `json:"series"`
	KeyOptions []KeyOption `json:"key_options"`
	Current    Period      `json:"current"`
	Previous   Period      `json:"previous"`
}

// Complete means every slot has data coverage, including the current live
// slot as of Report.AsOf; it does not mean that the current slot has ended.
// When false, whole-period metrics and rankings are deliberately suppressed.
type Period struct {
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
	Complete   bool      `json:"complete"`
	Totals     *Metrics  `json:"totals"`
	API        *Metrics  `json:"api"`
	ModelCount *int64    `json:"model_count"`
	Trend      []Bucket  `json:"trend"`
	Models     []Model   `json:"models"`
	Keys       []Key     `json:"keys"`
}

// Calls counts admitted generation jobs (one per job, not upstream retries).
// Money counts actual point postings at ledger occurred_at, not job creation.
type Metrics struct {
	Calls          int64  `json:"calls"`
	ChargedPoints  string `json:"charged_points"`
	RefundedPoints string `json:"refunded_points"`
	NetPoints      string `json:"net_points"`
}

type Bucket struct {
	Start    time.Time     `json:"start"`
	End      time.Time     `json:"end"`
	Source   string        `json:"source"` // live, snapshot, or missing
	Metrics  *Metrics      `json:"metrics"`
	APICalls *int64        `json:"api_calls"`
	KeyCalls []KeyCall     `json:"key_calls"`
	Series   []SeriesPoint `json:"series"`
}

type KeyCall struct {
	KeyID string `json:"key_id"`
	Alias string `json:"alias"`
	Calls int64  `json:"calls"`
}

type Series struct {
	ModelID     *string `json:"model_id"` // public call name; null is Other
	ModelName   string  `json:"model_name"`
	Other       bool    `json:"other"`
	ModelFilter string  `json:"model_filter,omitempty"` // owner-scoped drill-down selector
}

type SeriesPoint struct {
	ModelID *string `json:"model_id"`
	Metrics Metrics `json:"metrics"`
}

type Model struct {
	ModelID   string  `json:"model_id"`
	ModelName string  `json:"model_name"`
	Metrics   Metrics `json:"metrics"`
}

type Key struct {
	KeyID   string  `json:"key_id"`
	Alias   string  `json:"alias"`
	Metrics Metrics `json:"metrics"`
}

type KeyOption struct {
	KeyID  string `json:"key_id"`
	Alias  string `json:"alias"`
	Status string `json:"status"`
}

type modelNameProjection func(context.Context, []string) (map[string]string, error)

type Service struct {
	db         *pgxpool.Pool
	modelNames modelNameProjection
}

func New(pool *pgxpool.Pool) *Service { return &Service{db: pool} }

// WithPublicModelNames returns a read view that projects stable model IDs to
// public names. An empty mapped value means that model has no selectable name.
func (s *Service) WithPublicModelNames(project func(context.Context, []string) (map[string]string, error)) *Service {
	return &Service{db: s.db, modelNames: project}
}

func (s *Service) Read(ctx context.Context, ownerID string, q Query) (Report, error) {
	if q.Window == "" {
		q.Window = "7d"
	}
	var owner, key pgtype.UUID
	if !parseUUID(ownerID, &owner) || (q.KeyID != "" && !parseUUID(q.KeyID, &key)) ||
		(q.Window != "24h" && q.Window != "7d") {
		return Report{}, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return s.read(ctx, owner, key, q.Window)
}

func parseUUID(s string, u *pgtype.UUID) bool {
	return len(s) == 36 && s[8] == '-' && s[13] == '-' && s[18] == '-' && s[23] == '-' && u.Scan(s) == nil && u.Valid
}

// Run processes only completed days. The per-transaction advisory lock lets
// every API replica run this loop without producing concurrent rebuilds.
func (s *Service) Run(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		refreshCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		err := s.refresh(refreshCtx)
		cancel()
		if err != nil && ctx.Err() == nil {
			logger.Warn("creator statistics refresh failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func dayFloor(t time.Time) time.Time {
	t = t.In(reportingLocation)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, reportingLocation)
}

type windowPlan struct {
	start, currentStart, end, today time.Time
	count                           int
	hourly                          bool
}

func planWindow(now time.Time, window string) windowPlan {
	today := dayFloor(now)
	if window == "24h" {
		end := now.Truncate(time.Hour).In(reportingLocation).Add(time.Hour)
		return windowPlan{end.Add(-48 * time.Hour), end.Add(-24 * time.Hour), end, today, 24, true}
	}
	end := today.AddDate(0, 0, 1)
	return windowPlan{end.AddDate(0, 0, -14), end.AddDate(0, 0, -7), end, today, 7, false}
}

func (p windowPlan) slotAt(t time.Time) time.Time {
	if p.hourly {
		return t.Truncate(time.Hour).In(reportingLocation)
	}
	return dayFloor(t)
}

func (p windowPlan) next(t time.Time) time.Time {
	if p.hourly {
		return t.Add(time.Hour)
	}
	return t.AddDate(0, 0, 1)
}
