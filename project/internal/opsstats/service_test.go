package opsstats

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestNormalizeDays(t *testing.T) {
	for input, want := range map[int]int{-1: 7, 0: 7, 1: 1, 30: 30, 90: 90, 91: 90} {
		if got := normalizeDays(input); got != want {
			t.Errorf("normalizeDays(%d) = %d, want %d", input, got, want)
		}
	}
}

func TestFinanceResponseKeepsOnlyUsedTotalsAndDailyFields(t *testing.T) {
	raw, err := json.Marshal(Report{Trend: []Day{{}}})
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Finance map[string]json.RawMessage
		Trend   []map[string]json.RawMessage
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Finance) != 3 || out.Finance["net_points"] == nil || out.Finance["matched_upstream_usd"] == nil || out.Finance["verified_difference_usd"] == nil {
		t.Fatalf("unexpected totals: %s", raw)
	}
	for _, key := range []string{"matched_jobs", "unknown_jobs", "matched_net_points", "unknown_net_points"} {
		if _, exists := out.Trend[0][key]; exists {
			t.Fatalf("unused field %s in daily report", key)
		}
	}
	for _, key := range []string{"matched_points_usd", "coverage_ratio"} {
		if _, exists := out.Trend[0][key]; !exists {
			t.Fatalf("missing daily chart field %s", key)
		}
	}
}

func TestUnknownValuesEncodeAsNull(t *testing.T) {
	data, err := json.Marshal(Report{Trend: []Day{{}}, Models: []Model{}})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"generated_at", "queue"} {
		if value, ok := m[key]; !ok || value != nil {
			t.Errorf("%s: want explicit null, got %v (present=%v)", key, value, ok)
		}
	}
	finance := m["finance"].(map[string]any)
	for _, fields := range []struct {
		values map[string]any
		keys   []string
	}{
		{finance, []string{"matched_upstream_usd", "verified_difference_usd"}},
		{m["trend"].([]any)[0].(map[string]any), []string{"matched_points_usd", "coverage_ratio"}},
	} {
		for _, key := range fields.keys {
			if value, ok := fields.values[key]; !ok || value != nil {
				t.Errorf("%s: want explicit null, got %v (present=%v)", key, value, ok)
			}
		}
	}
}

func TestRefreshUsesFrozenConversionForCurrentAndLegacyJobs(t *testing.T) {
	for _, required := range []string{
		`LEFT JOIN public.price_versions p ON p.id=j.price_version_id AND p.offering_id=j.offering_id`,
		`CASE WHEN p.id IS NOT NULL THEN p.upstream_reference #>> '{aicost_billing,points_per_usd}'`,
		`ELSE to_jsonb(j) #>> '{model_billing_snapshot,upstream_reference,aicost_billing,points_per_usd}'`,
		`WHEN billing.rate ~ '^[0-9]{1,30}(\.[0-9]{1,30})?$'`,
	} {
		if !strings.Contains(refreshSQL, required) {
			t.Errorf("refresh SQL missing %q", required)
		}
	}
}

type rollbackDB struct{ pgx.Tx }

func (db rollbackDB) BeginTx(ctx context.Context, _ pgx.TxOptions) (pgx.Tx, error) {
	return db.Begin(ctx)
}

// Use a dedicated empty local integration database. All migration and fixture
// transactions are savepoints inside a rollback-only outer transaction.
func TestPostgresReport(t *testing.T) {
	url := os.Getenv("OPS_STATS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("OPS_STATS_TEST_DATABASE_URL not set")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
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
	defer tx.Rollback(context.Background()) //nolint:errcheck
	var empty bool
	if err := tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='public')`).Scan(&empty); err != nil || !empty {
		t.Fatalf("operations test requires an empty public schema (err=%v)", err)
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	execFile := func(path string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}
	exec(`SET LOCAL TIME ZONE 'America/New_York'`)
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("migrations missing: %v", err)
	}
	for _, file := range files {
		if filepath.Base(file) == "000028_ops_stats_charts.sql" {
			// A v27 projection does not contain the new chart metrics; the
			// upgrade must not advertise its generated_at as valid chart data.
			exec(`INSERT INTO public.ops_stats_refresh (generated_at) VALUES (transaction_timestamp())`)
		}
		execFile(file)
	}
	s := &Service{db: rollbackDB{tx}}
	read := func() Report {
		t.Helper()
		report, err := s.Read(ctx, 2)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	if blank := read(); blank.GeneratedAt != nil || len(blank.Trend) != 0 || blank.Finance.VerifiedDifferenceUSD != nil ||
		blank.ModelRankings.Calls == nil || blank.ModelRankings.Failed == nil || blank.ModelRankings.NetPoints == nil {
		t.Fatalf("report before collection: %+v", blank)
	}
	execFile("testdata/seed.sql")
	// Keep cutoff just after the test transaction's start even if it began on
	// an exact midnight, without relying on client/DB clock synchronization.
	var stamp time.Time
	if err := tx.QueryRow(ctx, `SELECT transaction_timestamp()+interval '1 microsecond'`).Scan(&stamp); err != nil {
		t.Fatal(err)
	}
	refresh := func() {
		t.Helper()
		if err := s.refresh(ctx, &stamp); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	first := read()
	if first.GeneratedAt == nil || !first.GeneratedAt.Equal(stamp) || len(first.Trend) != 2 || first.Trend[0].Jobs != 4 || first.Trend[0].Calls != 1 || first.Trend[0].Failed != 1 || first.Trend[1].Calls != 3 || first.Trend[1].SettlementPending != 1 {
		t.Fatalf("unexpected Beijing buckets: generated=%v trend=%+v", first.GeneratedAt, first.Trend)
	}
	const offering = "00000000-0000-0000-0000-000000000003"
	if len(first.Models) != 1 || first.Models[0].Calls != 4 || first.Models[0].ModelName != "Test Model" || first.Models[0].OfferingID != offering {
		t.Fatalf("upstream calls ranking: %+v", first.Models)
	}
	if first.Trend[0].ActiveUsers != 1 || first.Trend[1].ActiveUsers != 1 || first.Trend[1].CallsByType["text"] != 3 ||
		first.Trend[0].ChargedPoints != "18.000000" || first.Trend[0].RefundedPoints != "0.000000" ||
		deref(first.Trend[0].MatchedPointsUSD) != "10.000000000000" || first.Trend[1].MatchedPointsUSD != nil ||
		first.Trend[0].CoverageRatio == nil || *first.Trend[0].CoverageRatio != 1.0/3.0 ||
		first.Trend[1].CoverageRatio == nil || *first.Trend[1].CoverageRatio != 0 {
		t.Fatalf("chart cohorts: %+v", first.Trend)
	}
	f := first.Finance
	if f.NetPoints != "18.000000" || deref(f.MatchedUpstreamUSD) != "2.500000000000" || deref(f.VerifiedDifferenceUSD) != "7.500000000000" {
		t.Fatalf("partial match finance: %+v", f)
	}
	q := first.Queue
	if q == nil || q.Queued != 1 || q.SubmitUnknownStale != 1 || q.SettlementPendingStale != 1 || q.OldestSettlementPendingAt == nil || q.OldestSubmitUnknownAt == nil {
		t.Fatalf("live queue including old job outside reporting dates: %+v", q)
	}
	execFile("testdata/late.sql")
	if interim := read(); deref(interim.Finance.MatchedUpstreamUSD) != "2.500000000000" || interim.Queue == nil || interim.Queue.SettlementPending != 0 {
		t.Fatalf("live queue should change before materialized history: %+v", interim)
	}
	refresh()
	second := read()
	f = second.Finance
	if second.Trend[0].NetPoints != "14.000000" || second.Trend[0].RefundedPoints != "4.000000" ||
		second.Trend[1].NetPoints != "4.000000" || f.NetPoints != "18.000000" ||
		deref(f.MatchedUpstreamUSD) != "7.500000000000" || deref(f.VerifiedDifferenceUSD) != "10.500000000000" {
		t.Fatalf("late settlement/refund did not revise original cohorts: %+v, %+v", second.Trend, f)
	}
	refresh()
	if again := read(); !reflect.DeepEqual(second, again) {
		t.Fatalf("recomputation is not idempotent: %+v != %+v", second, again)
	}
	// A successful batch from before midnight cannot establish today's zeroes.
	exec(`UPDATE public.ops_stats_refresh SET generated_at=date_trunc('day',now(),'Asia/Shanghai')-interval '1 second'`)
	if stale := read(); len(stale.Trend) != 1 || stale.Trend[0].Date != second.Trend[0].Date {
		t.Fatalf("stale report displayed uncovered day: %+v", stale.Trend)
	}
	execFile("testdata/rankings.sql")
	refresh()
	charts := read()
	previousDay, today := charts.Trend[0], charts.Trend[1]
	if previousDay.ActiveUsers != 1 || today.ActiveUsers != 2 || previousDay.Calls != 43 ||
		previousDay.CallsByType["text"] != 1 || previousDay.CallsByType["image_generation"] != 42 || len(previousDay.CallsByType) != 2 {
		t.Fatalf("daily exact deduplication across model/half-hour and mixed call types: %+v", charts.Trend)
	}
	callsBefore := charts.ModelRankings.Calls
	if !reflect.DeepEqual(callsBefore, charts.Models) || len(callsBefore) != 20 || callsBefore[0].OfferingID != offering {
		t.Fatalf("calls Top 20 across all buckets: %+v", callsBefore)
	}
	for i, m := range callsBefore[1:] {
		if m.Jobs != 2 || (i > 0 && m.OfferingID <= callsBefore[i].OfferingID) {
			t.Fatalf("tied calls must stay distinct and sort by UUID: %+v", callsBefore)
		}
	}
	failed, points := charts.ModelRankings.Failed, charts.ModelRankings.NetPoints
	if len(failed) != 2 || failed[0].OfferingID == offering || failed[0].Failed != 2 || failed[0].Jobs != 2 ||
		failed[0].Calls != 0 || failed[0].Succeeded != 0 || len(points) != 20 || points[0].OfferingID != failed[0].OfferingID ||
		points[0].NetPoints != "50.000000" || points[1].OfferingID != offering || points[1].NetPoints != "18.000000" {
		t.Fatalf("independent rankings cannot be cut from calls Top 20: failed=%+v points=%+v", failed, points)
	}
	// Queue does not depend on the history tables being present.
	exec(`DROP TABLE public.ops_stats_model_half_hour`)
	if queue, err := s.ReadQueue(ctx); err != nil || queue.Queued != 1 {
		t.Fatalf("queue depends on missing history: %+v, %v", queue, err)
	}
}

func deref(value *string) string {
	if value == nil {
		return "<null>"
	}
	return *value
}
