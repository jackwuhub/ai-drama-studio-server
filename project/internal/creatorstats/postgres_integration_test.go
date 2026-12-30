package creatorstats

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type tempWriter struct{ pgx.Tx }

func (tx tempWriter) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return tx.Tx.Query(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}

func (tx tempWriter) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return tx.Tx.QueryRow(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}

func (tx tempWriter) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return tx.Tx.Exec(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}

// This executes the production SQL and migration against temporary relations
// inside a rolled-back PostgreSQL transaction. Never give it a shared DB URL.
func TestCreatorStatsPostgres(t *testing.T) {
	dsn := os.Getenv("CREATORSTATS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("CREATORSTATS_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(dsn); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := testdb.VerifyConnected(ctx, pool); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	q := tempWriter{tx}
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := q.Exec(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`SET LOCAL TIME ZONE 'America/New_York';
CREATE TEMP TABLE generation_jobs(id uuid PRIMARY KEY,user_id uuid NOT NULL,offering_id uuid NOT NULL,api_key_id uuid,
  reservation_id uuid UNIQUE,created_at timestamptz NOT NULL,updated_at timestamptz,status text,capability text,result_expires_at timestamptz);
CREATE TEMP TABLE wallet_ledger(user_id uuid,entry_type text,source_id uuid,occurred_at timestamptz,
  delta_available numeric(20,6),delta_reserved numeric(20,6));
CREATE TEMP TABLE xiaoxiao_billing_adjustments(id uuid PRIMARY KEY,job_id uuid);
CREATE TEMP TABLE audit_events(id uuid PRIMARY KEY,resource_id uuid,action text,resource_type text,outcome text,metadata jsonb);
 CREATE TEMP TABLE api_keys(id uuid PRIMARY KEY,user_id uuid,alias text,status text,created_at timestamptz,revoked_at timestamptz);`)
	migration, err := os.ReadFile("../../migrations/000029_creator_stats.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(strings.Replace(string(migration), "CREATE TABLE ", "CREATE TEMP TABLE ", 1))
	exec(`INSERT INTO api_keys VALUES
 ('00000000-0000-0000-0000-000000000010','00000000-0000-0000-0000-000000000001','owner key','revoked','2026-10-01Z','2026-11-18Z'),
 ('00000000-0000-0000-0000-000000000011','00000000-0000-0000-0000-000000000001','unused owned','active','2026-12-03Z',NULL),
 ('00000000-0000-0000-0000-000000000012','00000000-0000-0000-0000-000000000002','foreign','active','2026-12-03Z',NULL);
INSERT INTO generation_jobs(id,user_id,offering_id,api_key_id,reservation_id,created_at) VALUES
 ('00000000-0000-0000-0000-000000000020','00000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-000000000030','00000000-0000-0000-0000-000000000010',NULL,'2026-12-18 15:05Z'),
 ('00000000-0000-0000-0000-000000000021','00000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-000000000030',NULL,'00000000-0000-0000-0000-000000000060','2026-12-18 15:06Z'),
 ('00000000-0000-0000-0000-000000000022','00000000-0000-0000-0000-000000000002','00000000-0000-0000-0000-000000000030','00000000-0000-0000-0000-000000000012',NULL,'2026-12-18 16:00Z'),
 ('00000000-0000-0000-0000-000000000023','00000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-000000000030','00000000-0000-0000-0000-000000000010',NULL,'2026-12-19 15:10Z'),
 ('00000000-0000-0000-0000-000000000024','00000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-000000000030',NULL,NULL,'2026-12-19 16:30Z');
INSERT INTO audit_events VALUES
 ('00000000-0000-0000-0000-000000000040','00000000-0000-0000-0000-000000000020','generation.refunded','generation_job','succeeded','{"points":"100"}'),
 ('00000000-0000-0000-0000-000000000041','00000000-0000-0000-0000-000000000021','generation.refunded','generation_job','failed','{}');
INSERT INTO wallet_ledger VALUES
 ('00000000-0000-0000-0000-000000000001','generation_charge','00000000-0000-0000-0000-000000000060','2026-12-18 15:35Z',1.876544,-2.000000),
 ('00000000-0000-0000-0000-000000000002','generation_charge','00000000-0000-0000-0000-000000000022','2026-12-18 16:35Z',-50.000000,0),
 ('00000000-0000-0000-0000-000000000001','generation_charge','00000000-0000-0000-0000-000000000020','2026-12-19 15:25Z',-2.000001,0),
 ('00000000-0000-0000-0000-000000000001','generation_refund','00000000-0000-0000-0000-000000000040','2026-12-19 16:00Z',0.123457,0),
 ('00000000-0000-0000-0000-000000000001','generation_refund','00000000-0000-0000-0000-000000000041','2026-12-19 16:05Z',0.000001,0),
 ('00000000-0000-0000-0000-000000000001','generation_refund','00000000-0000-0000-0000-000000000049','2026-12-19 16:06Z','NaN',0),
 ('00000000-0000-0000-0000-000000000001','generation_release','00000000-0000-0000-0000-000000000020','2026-12-19 16:05Z',10,-10),
 ('00000000-0000-0000-0000-000000000001','generation_charge','00000000-0000-0000-0000-000000000023','2026-12-19 16:31Z',-3.000000,0);`)
	now := time.Date(2026, 12, 19, 16, 30, 0, 0, time.UTC)
	var owner, key, foreign, noKey pgtype.UUID
	parseUUID("00000000-0000-0000-0000-000000000001", &owner)
	parseUUID("00000000-0000-0000-0000-000000000010", &key)
	parseUUID("00000000-0000-0000-0000-000000000012", &foreign)
	project := func(context.Context, []string) (map[string]string, error) {
		return map[string]string{"00000000-0000-0000-0000-000000000030": "public-model"}, nil
	}
	read := func(window string, key pgtype.UUID) Report {
		t.Helper()
		report, err := readAt(ctx, q, owner, key, window, now, project)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	if _, err := readAt(ctx, q, owner, foreign, "24h", now, project); !errors.Is(err, ErrKeyNotFound) {
		t.Fatalf("foreign key: %v", err)
	}
	got := read("24h", noKey)
	if got.Current.Complete || len(got.KeyOptions) != 2 || got.Current.Trend[0].Metrics != nil || got.Current.Trend[0].Source != "missing" ||
		got.Current.Trend[23].Metrics.RefundedPoints != "0.123458" {
		t.Fatal("blank snapshots or live reporting incorrect", got.Current.Trend)
	}
	for i := 0; i < 5; i++ {
		if err := refreshAt(ctx, q, now); err != nil {
			t.Fatal(err)
		}
	}
	var markers, todayRows int
	if err := q.QueryRow(ctx, `SELECT count(*) FILTER (WHERE user_id IS NULL),
  count(*) FILTER (WHERE bucket_start>='2026-12-19T16:00:00Z') FROM public.creator_stats_hourly`).Scan(&markers, &todayRows); err != nil || markers != 14 || todayRows != 0 {
		t.Fatalf("coverage markers=%d, stored today=%d, error=%v", markers, todayRows, err)
	}
	got = read("24h", noKey)
	if !got.Current.Complete || !got.Previous.Complete || got.Current.Totals.Calls != 1 || got.Previous.Totals.Calls != 2 ||
		got.Previous.Totals.ChargedPoints != "0.123456" || got.Current.Totals.NetPoints != "1.876543" || len(got.KeyOptions) != 2 {
		t.Fatalf("24h totals: current=%+v previous=%+v options=%+v", got.Current.Totals, got.Previous.Totals, got.KeyOptions)
	}
	last := got.Current.Trend[23]
	if last.Source != "live" || last.Metrics.RefundedPoints != "0.123458" || *last.APICalls != 0 ||
		last.Series[1].Metrics.RefundedPoints != "0.000001" || last.End.Format(time.RFC3339) != "2026-12-20T01:00:00+08:00" {
		t.Fatalf("wrong live bucket: %+v", last)
	}
	got = read("7d", key)
	if !got.Current.Complete || got.Current.Totals.Calls != 2 || got.Current.Totals.NetPoints != "1.876544" ||
		got.Current.Trend[6].Metrics.RefundedPoints != "0.123457" || got.KeyOptions[0].KeyID != key.String() || got.KeyOptions[0].Status != "revoked" || len(got.Series) != 1 {
		t.Fatalf("7d key filter: totals=%+v options=%+v series=%+v", got.Current.Totals, got.KeyOptions, got.Series)
	}
	// A late posting appears only after the next eligible refresh of recent days.
	exec(`INSERT INTO wallet_ledger VALUES
 ('00000000-0000-0000-0000-000000000001','generation_charge','00000000-0000-0000-0000-000000000060','2026-12-19 15:30Z',-0.000002,0)`)
	if got := read("7d", noKey).Current.Totals.ChargedPoints; got != "2.123457" {
		t.Fatalf("read failed to use completed-day snapshot: %s", got)
	}
	for i := 0; i < 2; i++ {
		if err := refreshAt(ctx, q, now.Add(61*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if got := read("7d", noKey).Current.Totals.ChargedPoints; got != "2.123459" {
		t.Fatalf("late event not applied exactly once: %s", got)
	}
}
