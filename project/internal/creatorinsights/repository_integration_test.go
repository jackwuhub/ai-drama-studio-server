package creatorinsights

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type fixtureReader struct{ pgx.Tx }

func (r fixtureReader) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return r.Tx.Query(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}

func (r fixtureReader) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return r.Tx.QueryRow(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}

func TestCreatorInsightsPostgres(t *testing.T) {
	url := os.Getenv("CREATOR_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CREATOR_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
	const apiJob = "10000000-0000-0000-0000-000000000001"
	const webJob = "10000000-0000-0000-0000-000000000002"
	const foreignJob = "10000000-0000-0000-0000-000000000003"
	const spoofJob = "10000000-0000-0000-0000-000000000004"
	const foreignKey = "20000000-0000-0000-0000-000000000002"
	const reservation = "30000000-0000-0000-0000-000000000001"
	const offer = "40000000-0000-0000-0000-000000000001"
	const rebinding = "40000000-0000-0000-0000-000000000002"
	const price = "50000000-0000-0000-0000-000000000001"
	const aud = "60000000-0000-0000-0000-000000000001"
	const unrelated = "60000000-0000-0000-0000-000000000002"
	const audForeign = "60000000-0000-0000-0000-000000000003"
	for _, sql := range []string{
		`SET LOCAL TIME ZONE 'Asia/Shanghai'`,
		`CREATE TEMP TABLE api_keys(id uuid, user_id uuid, alias text, status text, expires_at timestamptz, points_limit numeric(20,6), consumed_points numeric(20,6), reserved_points numeric(20,6))`,
		`CREATE TEMP TABLE generation_jobs(id uuid, user_id uuid, api_key_id uuid, offering_id uuid, price_version_id uuid, reservation_id uuid, capability text, status text, created_at timestamptz, updated_at timestamptz, result_reference text, result_expires_at timestamptz)`,
		`CREATE TEMP TABLE model_offerings (id uuid PRIMARY KEY)`,
		`CREATE TEMP TABLE price_versions (id uuid,offering_id uuid)`,
		`CREATE TEMP TABLE upstream_calls (job_id uuid,sequence_no int,dispatch_review_id uuid,dispatch_activation_id uuid,observed_result jsonb,inline_result bytea,upstream_task_id text)`,
		`CREATE TEMP TABLE audit_events (id uuid,action text,resource_type text,resource_id uuid,outcome text)`,
		`CREATE TEMP TABLE wallet_ledger (id uuid, user_id uuid, entry_type text, source_id uuid, occurred_at timestamptz, delta_available numeric(20,6), delta_reserved numeric(20,6))`,
		`INSERT INTO model_offerings VALUES ('` + offer + `'),('` + rebinding + `')`,
		`INSERT INTO price_versions VALUES ('` + price + `','` + offer + `')`,
		`INSERT INTO api_keys VALUES
		  ('` + testKey + `','` + testOwner + `','mine','active',NULL,10,8,1),
		  ('` + foreignKey + `','` + testForeign + `','foreign','active',NULL,100,100,0),
		  (gen_random_uuid(),'` + testOwner + `','unlimited','active',NULL,NULL,100,0),
		  (gen_random_uuid(),'` + testOwner + `','expired','active',transaction_timestamp()-interval '1 second',100,100,0),
		  (gen_random_uuid(),'` + testOwner + `','revoked','revoked',NULL,100,100,0),
		  (gen_random_uuid(),'` + testOwner + `','above threshold','active',NULL,100,89,0)`,
		`INSERT INTO generation_jobs VALUES
		  ('` + apiJob + `','` + testOwner + `','` + testKey + `','` + offer + `','` + price + `',NULL,'image_generation','settlement_pending','2024-12-01Z',transaction_timestamp(),'https://example.invalid/image',transaction_timestamp()+interval '5 minutes'),
		  ('` + webJob + `','` + testOwner + `',NULL,'` + rebinding + `','` + price + `','` + reservation + `','text','succeeded','2024-12-01Z',transaction_timestamp(),NULL,NULL),
		  ('` + foreignJob + `','` + testForeign + `','` + foreignKey + `','` + offer + `','` + price + `',NULL,'image_generation','settlement_pending','2024-12-01Z',transaction_timestamp(),'inline-image',transaction_timestamp()+interval '5 minutes'),
		  ('` + spoofJob + `','` + testOwner + `',NULL,'` + offer + `','` + price + `',NULL,'image_generation','succeeded','2024-12-02Z',transaction_timestamp(),'inline-image',transaction_timestamp()+interval '5 minutes')`,
		`INSERT INTO upstream_calls SELECT id,1,NULL,'` + aud + `',jsonb_build_object('Reference',CASE WHEN id='` + spoofJob + `' THEN 'wrong-image' ELSE result_reference END,
		  'Expires', (to_jsonb(result_expires_at AT TIME ZONE 'UTC') #>> '{}') || 'Z'),NULL,NULL
		  FROM generation_jobs WHERE result_expires_at IS NOT NULL`,
		`INSERT INTO audit_events VALUES ('` + aud + `','generation.refunded','generation_job','` + apiJob + `','succeeded'),
		  ('` + audForeign + `','generation.refunded','generation_job','` + foreignJob + `','succeeded')`,
		`INSERT INTO wallet_ledger VALUES
		  (gen_random_uuid(),'` + testOwner + `','generation_charge','` + apiJob + `','2024-12-02 00:00:00Z',-2.5,0),
		  (gen_random_uuid(),'` + testOwner + `','generation_charge','` + reservation + `','2024-12-02 00:00:00Z',0.25,-2),
		  (gen_random_uuid(),'` + testOwner + `','generation_refund','` + aud + `','2024-12-02 00:00:00Z',1,0),
		  (gen_random_uuid(),'` + testOwner + `','generation_refund','` + audForeign + `','2024-12-02 00:00:00Z',0.5,0),
		  (gen_random_uuid(),'` + testOwner + `','generation_charge','` + unrelated + `','2024-12-02 00:00:00Z',-1,0),
		  (gen_random_uuid(),'` + testForeign + `','generation_charge','` + apiJob + `','2024-12-02 00:00:00Z',-10,0),
		  (gen_random_uuid(),'` + testOwner + `','generation_release','` + unrelated + `','2024-12-02 00:00:00Z',10,-10),
		  (gen_random_uuid(),'` + testOwner + `','generation_charge','` + unrelated + `','2024-12-03 00:00:00Z',-8,0)`,
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	s := &Service{q: fixtureReader{tx}}
	day := time.Date(2024, 12, 2, 0, 0, 0, 0, time.UTC)
	q := DetailQuery{Kind: "calls", Start: day.Add(-24 * time.Hour), End: day}
	page, err := s.Details(ctx, testOwner, q)
	if err != nil || len(page.Items) != 1 || page.Items[0].JobID != apiJob || page.Items[0].KeyAlias != "mine" || page.Items[0].Points != "" {
		t.Fatalf("calls %+v: %v", page, err)
	}
	q = DetailQuery{Kind: "points", Start: day, End: day.Add(24 * time.Hour), Limit: 2}
	seen := map[string]Detail{}
	for i := 0; i < 3; i++ {
		page, err := s.Details(ctx, testOwner, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range page.Items {
			if _, dup := seen[row.Points]; dup {
				t.Fatalf("duplicate/unstable point row: %+v", row)
			}
			seen[row.Points] = row
		}
		q.Cursor = page.NextCursor
	}
	if q.Cursor != "" || len(seen) != 5 || seen["2.500000"].JobID != apiJob || seen["1.750000"].JobID != webJob ||
		seen["-1.000000"].EntryType != "refund" || seen["-0.500000"].JobID != "" || seen["1.000000"].JobID != "" {
		t.Fatalf("point attribution mismatch: %#v", seen)
	}
	q.ModelFilter = fmt.Sprintf("%x", sha256.Sum256([]byte(testOwner+":"+offer)))
	page, err = s.Details(ctx, testOwner, q)
	if err != nil || len(page.Items) != 2 || page.NextCursor != "" || page.Items[0].JobID != apiJob || page.Items[1].JobID != apiJob || page.Items[0].OfferingID != offer {
		t.Fatalf("filtered points %+v: %v", page, err)
	}
	if page, err := s.Details(ctx, testForeign, q); err != nil || len(page.Items) != 0 {
		t.Fatalf("owner-scoped selector matched a different owner's activity: %+v, %v", page, err)
	}
	alerts, err := s.Alerts(ctx, testOwner)
	if err != nil || len(alerts.Items) != 3 || alerts.Truncated {
		t.Fatalf("alerts %+v: %v", alerts, err)
	}
	for _, a := range alerts.Items {
		switch a.Kind {
		case "settlement_pending":
			if deref(a.JobID) != apiJob || a.Destination != "task" {
				t.Fatalf("settlement: %+v", a)
			}
		case "media_expiring":
			if deref(a.JobID) != apiJob || a.Destination != "download" || a.ExpiresAt == nil {
				t.Fatalf("media: %+v", a)
			}
		case "key_low_quota":
			if deref(a.KeyID) != testKey || a.Destination != "api_keys" || deref(a.RemainingPoints) != "1.000000" {
				t.Fatalf("key: %+v", a)
			}
		default:
			t.Fatalf("unexpected alert: %+v", a)
		}
	}
	for _, sql := range []string{
		`ALTER TABLE generation_jobs ADD COLUMN model_billing_snapshot jsonb`,
		`UPDATE generation_jobs SET price_version_id=NULL,model_billing_snapshot='{"billing_unit":"request"}' WHERE id='` + apiJob + `'`,
		`UPDATE upstream_calls SET dispatch_activation_id=NULL WHERE job_id='` + apiJob + `'`,
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	current, err := s.Alerts(ctx, testOwner)
	if err != nil || !reflect.DeepEqual(current, alerts) {
		t.Fatalf("changing provenance removed valid alerts: current=%+v, legacy=%+v, error=%v", current, alerts, err)
	}
}
