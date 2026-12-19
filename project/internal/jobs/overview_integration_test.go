package jobs

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type overviewFixtureReader struct{ pgx.Tx }

func (r overviewFixtureReader) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return r.Tx.Query(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}

// JOBS_TEST_DATABASE_URL can reference a disposable local PostgreSQL database;
// the fixture uses only temporary relations and does not require migrations.
func TestUserOverviewPostgres(t *testing.T) {
	url := os.Getenv("JOBS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("JOBS_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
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
	const other = "00000000-0000-0000-0000-000000000002"
	for _, sql := range []string{
		`SET LOCAL TIME ZONE 'Australia/Perth'`,
		`CREATE TEMP TABLE generation_jobs(user_id uuid, capability text, created_at timestamptz)`,
		`CREATE TEMP TABLE wallet_ledger(user_id uuid, entry_type text, occurred_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT '2026-03-09 04:25:00Z', delta_available numeric(20,6), delta_reserved numeric(20,6))`,
		`INSERT INTO generation_jobs VALUES
 ('` + owner + `', 'video_generation', '2026-03-03 04:59:59Z'),
 ('` + owner + `', 'text', '2026-03-03 05:00:00Z'),
 ('` + owner + `', 'text', '2026-03-08 04:59:59Z'),
 ('` + owner + `', 'video_generation', '2026-03-08 05:00:00Z'),
 ('` + owner + `', 'image_generation', '2026-03-09 03:59:58Z'),
 ('` + owner + `', 'image_edit', '2026-03-09 03:59:59Z'),
 ('` + other + `', 'image_generation', '2026-03-09 03:59:59Z'),
 ('` + owner + `', 'video_generation', '2026-03-09 04:30:01Z')`,
		`INSERT INTO wallet_ledger(user_id,entry_type,occurred_at,delta_available,delta_reserved) VALUES
 ('` + owner + `', 'generation_charge', '2026-03-08 05:00:00Z', 0.876543, -1.999999),
 ('` + owner + `', 'generation_charge', '2026-03-09 03:59:59Z', -0.123456, -1.000000),
 ('` + owner + `', 'generation_refund', '2026-03-09 04:00:00Z', 2.000003, 0),
 ('` + other + `', 'generation_refund', '2026-03-09 04:00:00Z', 10.000000, 0),
 ('` + owner + `', 'manual_recharge', '2026-03-09 04:00:00Z', 100.000000, 0),
 ('` + owner + `', 'generation_reserve', '2026-03-09 04:00:00Z', -100.000000, 100.000000),
 ('` + owner + `', 'generation_release', '2026-03-09 04:00:00Z', 100.000000, -100.000000),
 ('` + owner + `', 'generation_charge', '2026-03-09 04:30:01Z', -100.000000, 0)`,
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	s := NewWithQueryer(pool, overviewFixtureReader{tx})
	now := time.Date(2026, 3, 9, 4, 30, 0, 0, time.UTC)
	const zero = "0.000000"
	got, err := s.userOverviewAt(ctx, owner, 7, "America/New_York", now)
	want := []OverviewDay{
		{"2026-03-03", 1, 0, 0, zero, zero, zero},
		{"2026-03-04", 0, 0, 0, zero, zero, zero},
		{"2026-03-05", 0, 0, 0, zero, zero, zero},
		{"2026-03-06", 0, 0, 0, zero, zero, zero},
		{"2026-03-07", 1, 0, 0, zero, zero, zero},
		{"2026-03-08", 0, 2, 1, "2.246912", zero, "2.246912"},
		{"2026-03-09", 0, 0, 0, zero, "2.000003", "-2.000003"},
	}
	if err != nil || !reflect.DeepEqual(got.Days, want) {
		t.Fatalf("7-day overview: %+v, %v", got, err)
	}
	got, err = s.userOverviewAt(ctx, owner, 30, "America/New_York", now)
	if err != nil || len(got.Days) != 30 || got.Days[0].Date != "2026-02-08" || got.Days[22].Video != 1 || !reflect.DeepEqual(got.Days[23:], want) {
		t.Fatalf("30-day overview: %+v, %v", got, err)
	}
}
