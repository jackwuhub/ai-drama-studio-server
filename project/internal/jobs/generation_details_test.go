package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestGenerationDetailsMissingAndUnsafeEvidence(t *testing.T) {
	const private = "https://example.invalid/private-input"
	for _, tc := range []struct {
		kind string
		in   detailEvidence
	}{
		{"text", detailEvidence{uncached: "0", historicalOutput: "0", cacheRead: "0", cacheWrite: "0"}},
		{"text", detailEvidence{input: "2", output: private}},
		{"image_edit", detailEvidence{requestedSize: private, width: "-1024", height: "10"}},
		{"video_generation", detailEvidence{requestedSize: private, requestedResolution: `{"url":"private"}`, requestedSeconds: `"9"`, width: "99", height: "99999999"}},
	} {
		if d := generationDetails(tc.kind, tc.in); d != nil {
			t.Errorf("accepted missing or private %s evidence: %+v", tc.kind, d)
		}
	}

	if d := generationDetails("text", detailEvidence{input: "0", output: "0"}); d == nil || *d.InputTokens != 0 || *d.OutputTokens != 0 {
		t.Fatalf("real reported zero lost: %+v", d)
	}

	d := generationDetails("video_generation", detailEvidence{requestedSeconds: "5", requestedResolution: "1440P", width: "720", height: "1280", input: "123"})
	body, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"requested_seconds":5,"requested_resolution":"1440p","video_resolution":{"width":720,"height":1280}}`
	if string(body) != want || strings.Contains(string(body), "input_tokens") {
		t.Fatalf("public video detail = %s", body)
	}
}

type detailFixtureReader struct{ pgx.Tx }

func (r detailFixtureReader) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return r.Tx.QueryRow(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}

func TestUserDetailPostgres(t *testing.T) {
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
	for _, sql := range []string{
		`CREATE TEMP TABLE generation_jobs(id uuid,user_id uuid,capability text,status text,offering_id integer,price_version_id integer,created_at timestamptz DEFAULT now(),updated_at timestamptz DEFAULT now(),charged_points numeric DEFAULT 0,reserved_points numeric DEFAULT 0,due_points numeric,refunded_points numeric DEFAULT 0,validated_parameters jsonb,result_reference text,result_expires_at timestamptz)`,
		`CREATE TEMP TABLE model_offerings(id integer,display_name text,public_model_id text)`,
		`CREATE TEMP TABLE price_versions(id integer,upstream_reference jsonb)`,
		`CREATE TEMP TABLE upstream_calls(id integer,job_id uuid,sequence_no integer,status text,dispatch_review_id uuid,observed_result jsonb)`,
		`CREATE TEMP TABLE usage_records(job_id uuid,upstream_call_id integer,sequence_no integer,source text,usage_dimensions jsonb)`,
		`INSERT INTO model_offerings VALUES (1,'Example','example')`,
		`INSERT INTO generation_jobs(id,user_id,capability,status,offering_id,validated_parameters) VALUES
	 ('00000000-0000-0000-0000-000000000010','` + owner + `','video_generation','succeeded',1,'{"count":5,"size":"https://private.invalid","resolution":"720p","prompt":"private prompt"}'),
	 ('00000000-0000-0000-0000-000000000011','` + owner + `','text','succeeded',1,'{}'),
	 ('00000000-0000-0000-0000-000000000012','` + owner + `','image_generation','failed',1,'{"size":"https://private.invalid"}')`,
		`INSERT INTO upstream_calls VALUES
	 (10,'00000000-0000-0000-0000-000000000010',1,'succeeded',NULL,'{"Reference":"private-result","result_width":1280,"result_height":720}'),
	 (11,'00000000-0000-0000-0000-000000000011',1,'succeeded',NULL,NULL)`,
		`INSERT INTO usage_records VALUES ('00000000-0000-0000-0000-000000000011',11,1,'upstream_log','{"uncached_input":6,"output":2,"cache_read":3,"cache_write":5,"private":"must not appear"}')`,
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	s := NewWithQueryer(pool, detailFixtureReader{tx})
	const video = "00000000-0000-0000-0000-000000000010"
	job, err := s.UserDetail(ctx, owner, video)
	if err != nil || job.Details == nil || job.Details.RequestedSeconds == nil || *job.Details.RequestedSeconds != 5 || job.Details.VideoResolution == nil || *job.Details.VideoResolution != (PixelSize{1280, 720}) {
		t.Fatalf("video detail: %+v, %v", job.Details, err)
	}
	job, err = s.UserDetail(ctx, owner, "00000000-0000-0000-0000-000000000011")
	if err != nil || job.Details == nil || *job.Details.InputTokens != 14 || *job.Details.OutputTokens != 2 {
		t.Fatalf("text detail: %+v, %v", job.Details, err)
	}
	job, err = s.UserDetail(ctx, owner, "00000000-0000-0000-0000-000000000012")
	if err != nil || job.Details != nil {
		t.Fatalf("legacy/private detail: %+v, %v", job.Details, err)
	}
	if _, err := s.UserDetail(ctx, "00000000-0000-0000-0000-000000000002", video); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign detail: %v", err)
	}
}
