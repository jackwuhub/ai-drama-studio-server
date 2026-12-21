package creatorstats

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type writer interface {
	queryer
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

var (
	liveEvents     = strings.NewReplacer("OWNER_JOBS", "AND j.user_id=$3", "OWNER_WALLET", "AND l.user_id=$3").Replace(eventRowsSQL)
	allEvents      = strings.NewReplacer("OWNER_JOBS", "", "OWNER_WALLET", "").Replace(eventRowsSQL)
	readHourlySQL  = strings.NewReplacer("LIVE_EVENTS", liveEvents, "BUCKET", strings.ReplaceAll(hourlyBucketSQL, "EVENT_TIME", "event_time")).Replace(reportRowsSQL)
	readDailySQL   = strings.NewReplacer("LIVE_EVENTS", liveEvents, "BUCKET", strings.ReplaceAll(dailyBucketSQL, "EVENT_TIME", "event_time")).Replace(reportRowsSQL)
	writeHourlySQL = strings.NewReplacer("EVENTS", allEvents, "BUCKET", strings.ReplaceAll(hourlyBucketSQL, "EVENT_TIME", "event_time")).Replace(writeDaySQL)
)

func (s *Service) read(ctx context.Context, owner, key pgtype.UUID, window string) (Report, error) {
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Report{}, fmt.Errorf("start creator statistics read: %w", err)
	}
	defer tx.Rollback(context.Background()) //nolint:errcheck
	var now time.Time
	if err := tx.QueryRow(ctx, dbTimeSQL).Scan(&now); err != nil {
		return Report{}, fmt.Errorf("read creator statistics clock: %w", err)
	}
	data, err := loadReportAt(ctx, tx, owner, key, window, now)
	if err != nil {
		return Report{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Report{}, err
	}
	// Release the read transaction before resolving names: this lookup may
	// need a different pool connection.
	if s.modelNames != nil {
		if err := projectReportModels(ctx, data.bySlot, s.modelNames); err != nil {
			return Report{}, err
		}
	}
	return data.report(window, now, owner.String()), nil
}

func readAt(ctx context.Context, q queryer, owner, key pgtype.UUID, window string, now time.Time, project modelNameProjection) (Report, error) {
	data, err := loadReportAt(ctx, q, owner, key, window, now)
	if err != nil {
		return Report{}, err
	}
	if project != nil {
		if err := projectReportModels(ctx, data.bySlot, project); err != nil {
			return Report{}, err
		}
	}
	return data.report(window, now, owner.String()), nil
}

type reportData struct {
	plan    windowPlan
	days    map[int64]bool
	bySlot  map[int64][]*reportRow
	options []KeyOption
}

func (d reportData) report(window string, now time.Time, ownerID string) Report {
	p := d.plan
	current := buildPeriod(p, p.currentStart, p.end, d.days, d.bySlot)
	previous := buildPeriod(p, p.start, p.currentStart, d.days, d.bySlot)
	series := attachSeries(&current, &previous, ownerID)
	return Report{Timezone, window, now.In(reportingLocation), series, d.options, current.period, previous.period}
}

func loadReportAt(ctx context.Context, q queryer, owner, key pgtype.UUID, window string, now time.Time) (reportData, error) {
	if key.Valid {
		var own bool
		if err := q.QueryRow(ctx, ownKeySQL, owner, key).Scan(&own); err != nil {
			return reportData{}, fmt.Errorf("authorize creator statistics key: %w", err)
		}
		if !own {
			return reportData{}, ErrKeyNotFound
		}
	}
	p := planWindow(now, window)
	markers, err := collect(ctx, q, dayMarkersSQL, pgx.RowTo[time.Time], dayFloor(p.start), p.today)
	if err != nil {
		return reportData{}, fmt.Errorf("read creator statistics coverage: %w", err)
	}
	days := make(map[int64]bool, len(markers))
	for _, day := range markers {
		days[day.Unix()] = true
	}
	stmt := readDailySQL
	if p.hourly {
		stmt = readHourlySQL
	}
	// Only today is queried live; share the same SQL snapshot with marker and
	// history reads. The 24h window can start after local midnight at rollover.
	rows, err := collect(ctx, q, stmt, func(row pgx.CollectableRow) (*reportRow, error) {
		r := &reportRow{}
		var charged, refunded string
		if err := row.Scan(&r.bucket, &r.offeringID, &r.keyID, &r.alias, &r.value.calls, &charged, &refunded); err != nil {
			return nil, err
		}
		return r, r.setPoints(charged, refunded)
	}, p.today, now, owner, key, p.start)
	if err != nil {
		return reportData{}, fmt.Errorf("read creator statistics rollups: %w", err)
	}
	bySlot := make(map[int64][]*reportRow, 2*p.count)
	liveKeyIDs := make([]pgtype.UUID, 0)
	liveKeys := make(map[string]bool)
	for _, row := range rows {
		bySlot[row.bucket.Unix()] = append(bySlot[row.bucket.Unix()], row)
		// An old revoked key can have a refund today even when its initial
		// jobs/charges are outside the retained period. Keep it selectable.
		if row.keyID != "" && !row.bucket.Before(p.today) && !liveKeys[row.keyID] {
			var id pgtype.UUID
			if parseUUID(row.keyID, &id) {
				liveKeys[row.keyID] = true
				liveKeyIDs = append(liveKeyIDs, id)
			}
		}
	}
	options, err := collect(ctx, q, keyOptionsSQL, func(row pgx.CollectableRow) (KeyOption, error) {
		var k KeyOption
		err := row.Scan(&k.KeyID, &k.Alias, &k.Status)
		return k, err
	}, owner, key, p.today.AddDate(0, 0, -retainDays), liveKeyIDs)
	if err != nil {
		return reportData{}, fmt.Errorf("read creator statistics key options: %w", err)
	}
	return reportData{p, days, bySlot, options}, nil
}

func (s *Service) refresh(ctx context.Context) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("start creator statistics refresh: %w", err)
	}
	defer tx.Rollback(context.Background()) //nolint:errcheck
	var locked bool
	if err := tx.QueryRow(ctx, tryRefreshLockSQL).Scan(&locked); err != nil {
		return fmt.Errorf("lock creator statistics refresh: %w", err)
	}
	if !locked {
		return nil
	}
	var now time.Time
	if err := tx.QueryRow(ctx, dbTimeSQL).Scan(&now); err != nil {
		return fmt.Errorf("read creator statistics refresh clock: %w", err)
	}
	if err := refreshAt(ctx, tx, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// The caller owns one transaction (and, in production, the advisory lock).
// In particular, a failed rewrite cannot leave a visible missing-coverage day.
func refreshAt(ctx context.Context, tx writer, now time.Time) error {
	today := dayFloor(now)
	if _, err := tx.Exec(ctx, trimSnapshotsSQL, today.AddDate(0, 0, -retainDays)); err != nil {
		return fmt.Errorf("prune creator statistics: %w", err)
	}
	days, err := collect(ctx, tx, refreshDaysSQL, pgx.RowTo[time.Time], today, retainDays, lateDays, now, batchDays)
	if err != nil {
		return fmt.Errorf("select creator statistics refresh dates: %w", err)
	}
	for _, day := range days {
		end := day.In(reportingLocation).AddDate(0, 0, 1)
		if _, err := tx.Exec(ctx, clearDaySQL, day, end); err != nil {
			return fmt.Errorf("clear stale creator statistics day: %w", err)
		}
		if _, err := tx.Exec(ctx, writeHourlySQL, day, end, now); err != nil {
			return fmt.Errorf("roll up creator statistics day: %w", err)
		}
	}
	return nil
}

func collect[T any](ctx context.Context, q queryer, stmt string, scan pgx.RowToFunc[T], args ...any) ([]T, error) {
	rows, err := q.Query(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]T{}, rows, scan)
}
