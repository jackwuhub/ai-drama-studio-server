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
		{"image_edit", detailEvidence{mediaDetailEvidence: mediaDetailEvidence{requestedSize: private, width: "-1024", height: "10", requestedQuality: "SECRET", requestedAspectRatio: "SGVsbG8=", requestedImageFormat: "token", requestedImageCount: "31", referenceImageCount: "6"}}},
		{"video_generation", detailEvidence{mediaDetailEvidence: mediaDetailEvidence{requestedResolution: `{"url":"private"}`, requestedSeconds: `"9"`, width: "99", height: "99999999", requestedFPS: "133", referenceVideoCount: "11", referenceAudioCount: "-7"}}},
	} {
		if d := generationDetails(tc.kind, tc.in); d != nil {
			t.Errorf("accepted missing or private %s evidence: %+v", tc.kind, d)
		}
	}

	if d := generationDetails("text", detailEvidence{input: "0", output: "0"}); d == nil || *d.InputTokens != 0 || *d.OutputTokens != 0 {
		t.Fatalf("real reported zero lost: %+v", d)
	}

	d := generationDetails("video_generation", detailEvidence{input: "123", mediaDetailEvidence: mediaDetailEvidence{requestedSeconds: "5", requestedResolution: "1440P", width: "720", height: "1280"}})
	body, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"requested_seconds":5,"requested_resolution":"1440p","video_resolution":{"width":720,"height":1280}}`
	if string(body) != want || strings.Contains(string(body), "input_tokens") {
		t.Fatalf("public video detail = %s", body)
	}
}

func TestImageEditDetailKeepsReferenceCountSeparateFromOutput(t *testing.T) {
	d := generationDetails("image_edit", detailEvidence{mediaDetailEvidence: mediaDetailEvidence{requestedImageCount: "1", referenceImageCount: "3"}})
	if d == nil || d.ReferenceImageCount != 3 || d.RequestedImageCount != 1 {
		t.Fatalf("wrong image edit projection: %+v", d)
	}
}

func TestAdminMediaDetailReadScopeAndProjection(t *testing.T) {
	const id = "00000000-0000-0000-0000-000000000010"
	q := &mockQueryer{detail: mockReadRow{id, "video_generation", "", "1080p", "16:9", "", "", "", "", "60", "", "1", "", "", "", "",
		[]byte(`{"capabilities":[{"id":"video_generation","parameters":[{"name":"resolution","label":"分辨率","type":"enum","options":["1080p"]}]}]}`), []byte(`{"resolution":"1080p"}`)}}
	s := NewWithQueryer(&pgxpool.Pool{}, q)
	detail, err := s.AdminMediaDetail(t.Context(), id)
	if err != nil || q.calls != 1 || len(q.args) != 1 || q.args[0] != id || q.query != adminMediaDetailSQL {
		t.Fatalf("admin detail query = %q, %v, %v", q.query, q.args, err)
	}
	body, err := json.Marshal(detail)
	if err != nil || string(body) != `{"id":"00000000-0000-0000-0000-000000000010","type":"video","details":{"parameters":[{"name":"resolution","label":"分辨率","value":"1080p"}],"requested_resolution":"1080p"}}` {
		t.Fatalf("operator media projection: %s, %v", body, err)
	}
	if _, err := s.AdminMediaDetail(t.Context(), "unsafe id"); !errors.Is(err, ErrInvalid) || q.calls != 1 {
		t.Fatalf("bad ID reached query: %v", err)
	}
	q.rowError = pgx.ErrNoRows
	if _, err := s.AdminMediaDetail(t.Context(), id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing task: %v", err)
	}
}

func TestAdminGenerationDetailExposesUpstreamIDForText(t *testing.T) {
	const id = "00000000-0000-0000-0000-000000000010"
	q := &mockQueryer{detail: mockReadRow{id, "text", "provider-1", true, true, "submit_unknown", "unconfirmed", "response_incomplete", "submission_unconfirmed", "awaiting_calculation", "awaiting_evidence", "token", "response_usage", "14", "0", false, false, (*string)(nil), "token", "response_usage"}}
	s := NewWithQueryer(&pgxpool.Pool{}, q)
	detail, err := s.AdminGenerationDetail(t.Context(), id)
	if err != nil || q.query != adminUpstreamDetailSQL || q.calls != 1 || detail.UpstreamRequestID != "provider-1" || !detail.CanManuallySettle || !detail.CanClose || detail.Details != nil ||
		detail.Status != "submit_unknown" || detail.DeliveryStatus != "unconfirmed" || detail.StatusReason != "response_incomplete" || detail.ReviewReason != "submission_unconfirmed" || detail.BillingStage != "awaiting_calculation" || detail.SettlementStatus != "awaiting_evidence" {
		t.Fatalf("unexpected text detail: %+v, %v", detail, err)
	}
	if b := detail.BillingDetails; b == nil || b.PricingMode != "token" || b.UsageSource != "response" || *b.InputTokens != 14 || *b.OutputTokens != 0 || *b.TotalTokens != 14 || detail.SettlementReason != "awaiting_evidence" {
		t.Fatalf("unexpected billing detail: %+v", detail)
	}
}

type detailFixtureReader struct{ pgx.Tx }

func (r detailFixtureReader) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return r.Tx.QueryRow(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}

func (r detailFixtureReader) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return r.Tx.Query(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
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
		`CREATE TEMP TABLE generation_jobs(id uuid,user_id uuid,capability text,status text,offering_id integer,price_version_id integer,created_at timestamptz DEFAULT now(),updated_at timestamptz DEFAULT now(),charged_points numeric DEFAULT 0,reserved_points numeric DEFAULT 0,due_points numeric,refunded_points numeric DEFAULT 0,validated_parameters jsonb,result_reference text,result_expires_at timestamptz,reservation_id uuid,billing_pending_since timestamptz)`,
		`CREATE TEMP TABLE wallet_ledger(user_id uuid,source_id uuid,entry_type text,delta_available numeric,delta_reserved numeric)`,
		`CREATE TEMP TABLE xiaoxiao_billing_adjustments(id uuid,job_id uuid)`,
		`CREATE TEMP TABLE skill_continuity_recognitions(child_job_id uuid)`,
		`CREATE TEMP TABLE model_offerings(id integer,display_name text,public_model_id text)`,
		`CREATE TEMP TABLE model_current_configurations(offering_id integer,specification jsonb)`,
		`CREATE TEMP TABLE price_versions(id integer,offering_id integer,upstream_reference jsonb)`,
		`CREATE TEMP TABLE upstream_calls(id integer,job_id uuid,sequence_no integer,status text,dispatch_review_id uuid,observed_result jsonb,submitted_at timestamptz,completed_at timestamptz,reconciliation_status text)`,
		`CREATE TEMP TABLE usage_records(job_id uuid,upstream_call_id integer,sequence_no integer,source text,usage_dimensions jsonb)`,
		`INSERT INTO model_offerings VALUES (1,'Example','example')`,
		`INSERT INTO model_current_configurations VALUES (1,'{"capabilities":[{"id":"video_generation","parameters":[{"name":"duration_seconds","label":"时长","type":"integer"},{"name":"resolution","label":"分辨率","type":"enum","options":["720p","1080p"]},{"name":"aspect_ratio","label":"比例","type":"enum","options":["16:9"]},{"name":"fps","label":"帧率","type":"integer"}],"inputs":[{"name":"reference_videos","label":"参考视频","type":"media"}]}]}')`,
		`INSERT INTO generation_jobs(id,user_id,capability,status,offering_id,validated_parameters) VALUES
	 ('00000000-0000-0000-0000-000000000010','` + owner + `','video_generation','succeeded',1,'{"count":5,"size":"https://private.invalid","resolution":"720p","prompt":"private prompt"}'),
	 ('00000000-0000-0000-0000-000000000011','` + owner + `','text','succeeded',1,'{}'),
	 ('00000000-0000-0000-0000-000000000012','` + owner + `','image_generation','failed',1,'{"size":"https://private.invalid"}')`,
		`INSERT INTO upstream_calls(id,job_id,sequence_no,status,dispatch_review_id,observed_result) VALUES
	 (10,'00000000-0000-0000-0000-000000000010',1,'succeeded',NULL,'{"Reference":"aicost-video:task","result_width":1280,"result_height":720}'),
	 (11,'00000000-0000-0000-0000-000000000011',1,'succeeded',NULL,NULL)`,
		`INSERT INTO price_versions VALUES (1,1,'{"upstream_spec":{"icon":"gemini"}}')`,
		`UPDATE generation_jobs SET price_version_id=1,result_reference='aicost-video:task',result_expires_at=statement_timestamp()+interval '1 day' WHERE id='00000000-0000-0000-0000-000000000010'`,
		`UPDATE upstream_calls SET dispatch_review_id='00000000-0000-0000-0000-000000000123' WHERE id=10`,
		`INSERT INTO usage_records VALUES ('00000000-0000-0000-0000-000000000011',11,1,'upstream_log','{"uncached_input":6,"output":2,"cache_read":3,"cache_write":5,"private":"must not appear"}')`,
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	s := NewWithQueryer(pool, detailFixtureReader{tx})
	const video = "00000000-0000-0000-0000-000000000010"
	job, err := s.UserDetail(ctx, owner, video)
	if err != nil || job.Details == nil || len(job.Details.Parameters) != 2 || job.Details.Parameters[0].Value != "5" || job.Details.VideoResolution == nil || *job.Details.VideoResolution != (PixelSize{1280, 720}) {
		t.Fatalf("video detail: %+v, %v", job.Details, err)
	}
	if !job.DownloadAvailable || job.ResultState != "available" || job.Icon != "gemini" {
		t.Fatalf("legacy result or icon changed before snapshot migration: %+v", job)
	}
	admin, err := s.AdminMediaDetail(ctx, video)
	if err != nil || admin.ID != video || admin.Type != "video" || admin.Details == nil || len(admin.Details.Parameters) != 2 || admin.Details.Parameters[0].Value != "5" {
		t.Fatalf("admin media detail: %+v, %v", admin, err)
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
	if _, err := s.AdminMediaDetail(ctx, "00000000-0000-0000-0000-000000000011"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("admin media endpoint does not enrich text: %v", err)
	}
	if _, err = tx.Exec(ctx, `ALTER TABLE generation_jobs ADD COLUMN media_request_settings jsonb`); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `UPDATE generation_jobs SET media_request_settings='{"requested_resolution":"1080p","requested_aspect_ratio":"16:9","requested_fps":60,"reference_video_count":1,"reference_audio_count":"1","prompt":"private prompt","url":"https://private.invalid"}' WHERE id=$1`, video); err != nil {
		t.Fatal(err)
	}
	list, err := (readRepository{q: detailFixtureReader{tx}}).userList(ctx, owner, UserFilter{Type: "video"}, nil, 10)
	if err != nil || len(list) != 1 || list[0].MediaSummary == nil ||
		list[0].MediaSummary.RequestedResolution != "1080p" || list[0].MediaSummary.RequestedAspectRatio != "16:9" {
		t.Fatalf("list media summary: %+v, %v", list, err)
	}
	if body, err := json.Marshal(list[0].MediaSummary); err != nil || strings.Contains(string(body), "private") {
		t.Fatalf("list summary includes private data: %s, %v", body, err)
	}
	job, err = s.UserDetail(ctx, owner, video)
	if err != nil || job.Details == nil || len(job.Details.Parameters) != 4 || job.Details.Parameters[0].Value != "1080p" || job.Details.Parameters[1].Value != "16:9" || job.Details.Parameters[2].Value != "60" || job.Details.Parameters[3].Value != "1" {
		t.Fatalf("snapshot detail: %+v, %v", job.Details, err)
	}
	if body, err := json.Marshal(job.Details); err != nil || strings.Contains(string(body), "private") {
		t.Fatalf("snapshot includes private data: %s, %v", body, err)
	}
	if _, err = tx.Exec(ctx, `UPDATE generation_jobs SET media_request_settings='{}' WHERE id=$1`, video); err != nil {
		t.Fatal(err)
	}
	job, err = s.UserDetail(ctx, owner, video)
	if err != nil || job.Details == nil || job.Details.MediaRequestSettings != (MediaRequestSettings{}) || job.Details.VideoResolution == nil {
		t.Fatalf("empty snapshot fell back to billing data or lost observation: %+v, %v", job.Details, err)
	}
	if _, err := tx.Exec(ctx, `ALTER TABLE generation_jobs ADD COLUMN model_billing_snapshot jsonb`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE generation_jobs SET price_version_id=NULL,
		model_billing_snapshot='{"billing_unit":"request","upstream_reference":{"upstream_spec":{"icon":"openai"}}}' WHERE id=$1`, video); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE upstream_calls SET dispatch_review_id=NULL WHERE id=10`); err != nil {
		t.Fatal(err)
	}
	job, err = s.UserDetail(ctx, owner, video)
	if err != nil || !job.DownloadAvailable || job.ResultState != "available" || job.ResultExpiresAt == nil || job.Icon != "openai" {
		t.Fatalf("current result without review, activation or price version: %+v, %v", job, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE generation_jobs SET price_version_id=1,
		model_billing_snapshot='{"config_token":"fixture","max_points":null}' WHERE id=$1`, video); err != nil {
		t.Fatal(err)
	}
	job, err = s.UserDetail(ctx, owner, video)
	if err != nil || !job.DownloadAvailable || job.ResultState != "available" || job.Icon != "gemini" {
		t.Fatalf("compact result and versioned icon: %+v, %v", job, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE generation_jobs SET status='running' WHERE id=$1`, video); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE upstream_calls SET observed_result='{"Reference":"aicost-video:task","result_width":1280,"result_height":720}' WHERE id=10`); err != nil {
		t.Fatal(err)
	}
	job, err = s.UserDetail(ctx, owner, video)
	if err != nil || job.DeliveryStatus != "delivered" || job.SettlementStatus != "awaiting_evidence" || !job.DownloadAvailable || job.ActualChargedPoints != nil || job.DuePoints != nil {
		t.Fatalf("verified result should be visible without fabricating or waiting for the bill: %+v, %v", job, err)
	}
}
