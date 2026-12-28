package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Use a savepoint inside the fixture transaction so the public-schema tables
// and their synthetic history are always rolled back.
type consumptionFixture struct{ pgx.Tx }

func (f consumptionFixture) BeginTx(ctx context.Context, _ pgx.TxOptions) (pgx.Tx, error) {
	return f.Begin(ctx)
}

func TestFilteredConsumptionPostgres(t *testing.T) {
	url := os.Getenv("WALLET_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("WALLET_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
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
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, sql := range []string{
		`CREATE TABLE public.users (id uuid PRIMARY KEY)`,
		`CREATE TABLE public.wallets (user_id uuid, available_points numeric(20,6), reserved_points numeric(20,6), version bigint)`,
		`CREATE TABLE public.recharges (id uuid, user_id uuid, points numeric(20,6))`,
		`CREATE TABLE public.recharge_reversals (recharge_id uuid, recovered_points numeric(20,6))`,
		`CREATE TABLE public.api_keys (id uuid PRIMARY KEY, user_id uuid, status text, alias text, UNIQUE(id,user_id))`,
		`CREATE TABLE public.model_offerings (id uuid PRIMARY KEY, status text, display_name text, upstream_model_id text)`,
		`CREATE TABLE public.generation_jobs (id uuid PRIMARY KEY, user_id uuid, api_key_id uuid, offering_id uuid REFERENCES public.model_offerings(id),
		 created_at timestamptz, capability text, status text DEFAULT 'succeeded', reservation_id uuid, price_version_id uuid,
		 charged_points numeric(20,6) DEFAULT 1, refunded_points numeric(20,6) DEFAULT 0, reserved_points numeric(20,6) DEFAULT 0,
		 due_points numeric(20,6), task_completed_at timestamptz, model_billing_snapshot jsonb, validated_parameters jsonb, FOREIGN KEY(api_key_id,user_id) REFERENCES public.api_keys(id,user_id))`,
		`CREATE TABLE public.upstream_calls (id uuid PRIMARY KEY, job_id uuid, sequence_no integer, observed_result jsonb, upstream_request_id text, upstream_model_id text, reconciliation_status text,
		 status text, upstream_task_id text, submitted_at timestamptz, completed_at timestamptz, consume_raw numeric, refund_raw numeric, UNIQUE(job_id,sequence_no))`,
		`CREATE TABLE public.xiaoxiao_billing_adjustments (id uuid PRIMARY KEY, job_id uuid)`,
		`CREATE TABLE public.xiaoxiao_statement_confirmations (call_id uuid PRIMARY KEY, request_id text, provider_model text, matched_tier text)`,
		`CREATE TABLE public.usage_records (job_id uuid, upstream_call_id uuid, sequence_no integer, usage_dimensions jsonb, source text, reconciliation_status text, upstream_event_id text, UNIQUE(job_id,sequence_no))`,
		`CREATE TABLE public.price_versions (id uuid, offering_id uuid, billing_unit text, upstream_reference jsonb, pricing_rule jsonb)`,
		`CREATE TABLE public.wallet_ledger (user_id uuid, source_id uuid, entry_type text, delta_reserved numeric(20,6), delta_available numeric(20,6))`,
	} {
		exec(sql)
	}
	const (
		owner         = "00000000-0000-4000-8000-000000000001"
		otherOwner    = "00000000-0000-4000-8000-000000000002"
		retiredKey    = "00000000-0000-4000-8000-000000000003"
		activeKey     = "00000000-0000-4000-8000-000000000004"
		foreignKey    = "00000000-0000-4000-8000-000000000005"
		retiredModel  = "00000000-0000-4000-8000-000000000006"
		otherModel    = "00000000-0000-4000-8000-000000000007"
		foreignModel  = "00000000-0000-4000-8000-000000000008"
		unsafeModel   = "00000000-0000-4000-8000-000000000009"
		idleOwner     = "00000000-0000-4000-8000-000000000018"
		unsafeJob     = "00000000-0000-4000-8000-000000000019"
		olderMatch    = "00000000-0000-4000-8000-000000000010"
		newerMatch    = "00000000-0000-4000-8000-000000000011"
		otherKeyJob   = "00000000-0000-4000-8000-000000000012"
		otherModelJob = "00000000-0000-4000-8000-000000000013"
		foreignJob    = "00000000-0000-4000-8000-000000000014"
		directJob     = "00000000-0000-4000-8000-000000000015"
		otherTypeJob  = "00000000-0000-4000-8000-000000000016"
		outOfRangeJob = "00000000-0000-4000-8000-000000000017"
	)
	exec(`INSERT INTO public.users VALUES ($1), ($2), ($3)`, owner, otherOwner, idleOwner)
	exec(`INSERT INTO public.api_keys (id,user_id,status) VALUES ($1,$2,'revoked'), ($3,$2,'active'), ($4,$5,'active')`, retiredKey, owner, activeKey, foreignKey, otherOwner)
	exec(`INSERT INTO public.model_offerings VALUES
		($1,'retired','Shared model name','provider/old-model'),
		($2,'published','Shared model name','provider/other-model'),
		($3,'published','Foreign model','provider/foreign-model'),
		($4,'retired','Model provider/Test-Only-Unsafe','provider/test-only-unsafe')`, retiredModel, otherModel, foreignModel, unsafeModel)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	from, to := at, at.Add(time.Hour)
	for _, row := range [][]any{
		{olderMatch, owner, retiredKey, retiredModel, at, "image_generation"},
		{newerMatch, owner, retiredKey, retiredModel, at, "image_edit"},
		{otherKeyJob, owner, activeKey, retiredModel, at, "image_generation"},
		{otherModelJob, owner, retiredKey, otherModel, at, "image_generation"},
		{foreignJob, otherOwner, foreignKey, foreignModel, at, "image_generation"},
		{directJob, owner, nil, retiredModel, at, "image_generation"},
		{otherTypeJob, owner, retiredKey, retiredModel, at, "video_generation"},
		{outOfRangeJob, owner, retiredKey, retiredModel, to, "image_generation"},
		{unsafeJob, owner, nil, unsafeModel, to, "video_generation"},
	} {
		exec(`INSERT INTO public.generation_jobs (id,user_id,api_key_id,offering_id,created_at,capability) VALUES ($1,$2,$3,$4,$5,$6)`, row...)
	}
	exec(`UPDATE public.generation_jobs SET charged_points=0 WHERE id IN ($1,$2)`, otherModelJob, unsafeJob)
	read := func(filter ConsumptionFilter, cursor string, limit int) ConsumptionPage {
		t.Helper()
		page, err := consumptionHistory(ctx, consumptionFixture{tx}, owner, filter, cursor, limit)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	filter := ConsumptionFilter{Category: "image", APIKeyID: retiredKey, OfferingID: retiredModel, From: &from, To: &to}
	first, all := read(filter, "", 1), read(ConsumptionFilter{}, "", 20)
	if len(first.Items) != 1 || first.Items[0].JobID != newerMatch || first.Items[0].OfferingID != retiredModel || first.Items[0].Model != "" || first.NextCursor != newerMatch {
		t.Fatalf("first filtered page: %+v", first)
	}
	if len(all.Items) != 8 || first.TotalConsumedPoints != "6.000000" || first.TotalConsumedPoints != all.TotalConsumedPoints ||
		first.UsageByType != all.UsageByType || !reflect.DeepEqual(first.UsageByModel, all.UsageByModel) {
		t.Fatalf("filters changed owner scope or aggregate totals: filtered %+v; all %+v", first, all)
	}
	wantFilters := []ConsumptionModelFilter{
		{OfferingID: unsafeModel},
		{OfferingID: retiredModel, Model: "Shared model name"},
		{OfferingID: otherModel, Model: "Shared model name"},
	}
	if !reflect.DeepEqual(first.ModelFilters, wantFilters) || !reflect.DeepEqual(all.ModelFilters, wantFilters) {
		t.Fatalf("filters must retain all own distinct offerings (even retired, zero-charge or same name): filtered %+v; all %+v", first.ModelFilters, all.ModelFilters)
	}
	idle, err := consumptionHistory(ctx, consumptionFixture{tx}, idleOwner, ConsumptionFilter{}, "", 20)
	if err != nil || idle.ModelFilters == nil || len(idle.ModelFilters) != 0 {
		t.Fatalf("no own jobs should return an empty model options array: %+v, %v", idle, err)
	}
	next := read(filter, first.NextCursor, 1)
	if len(next.Items) != 1 || next.Items[0].JobID != olderMatch || next.NextCursor != "" || !reflect.DeepEqual(next.ModelFilters, wantFilters) {
		t.Fatalf("next filtered page: %+v", next)
	}
	const price = "00000000-0000-4000-8000-000000000020"
	exec(`ALTER TABLE public.generation_jobs ADD COLUMN IF NOT EXISTS model_billing_snapshot jsonb`)
	exec(`INSERT INTO public.price_versions VALUES ($1,$2,'image','{"upstream_spec":{"icon":"gemini"}}')`, price, retiredModel)
	exec(`UPDATE public.generation_jobs SET price_version_id=$1 WHERE id=$2`, price, olderMatch)
	exec(`UPDATE public.generation_jobs SET model_billing_snapshot='{"billing_unit":"request","upstream_reference":{"upstream_spec":{"icon":"openai"}}}' WHERE id=$1`, newerMatch)
	withSnapshot := read(filter, "", 20)
	if len(withSnapshot.Items) != 2 || withSnapshot.Items[0].BillingUnit != "request" || withSnapshot.Items[0].Icon != "openai" ||
		withSnapshot.Items[1].BillingUnit != "image" || withSnapshot.Items[1].Icon != "gemini" {
		t.Fatalf("current or legacy billing details missing: %+v", withSnapshot.Items)
	}
	exec(`UPDATE public.generation_jobs SET model_billing_snapshot='{"config_token":"fixture","max_points":6}' WHERE id=$1`, olderMatch)
	if compact := read(filter, "", 20); !reflect.DeepEqual(compact.Items, withSnapshot.Items) {
		t.Fatalf("compact admission lost its versioned billing fields: %+v", compact.Items)
	}
	for _, cursor := range []string{otherKeyJob, otherModelJob, foreignJob, directJob, otherTypeJob, outOfRangeJob} {
		if _, err := consumptionHistory(ctx, consumptionFixture{tx}, owner, filter, cursor, 1); !errors.Is(err, ErrInput) {
			t.Errorf("out-of-scope cursor accepted (%s): %v", cursor, err)
		}
	}
	if page := read(ConsumptionFilter{APIKeyID: foreignKey, OfferingID: retiredModel}, "", 1); len(page.Items) != 0 || page.NextCursor != "" || !reflect.DeepEqual(page.ModelFilters, wantFilters) {
		t.Fatalf("foreign Key matched owner history: %+v", page)
	}
	if page := read(ConsumptionFilter{APIKeyID: retiredKey}, "", 20); len(page.Items) != 5 {
		t.Fatalf("Key-only filter: %+v", page)
	}
	if page := read(ConsumptionFilter{OfferingID: retiredModel}, "", 20); len(page.Items) != 6 {
		t.Fatalf("model-only filter: %+v", page)
	}
	response, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"api_key_id", "upstream", "public_model_id", retiredKey, foreignModel, "provider/Test-Only-Unsafe"} {
		if strings.Contains(string(response), private) {
			t.Errorf("response exposes filter field or value %q", private)
		}
	}
	var wire struct {
		Items        []map[string]any    `json:"items"`
		ModelFilters []map[string]string `json:"model_filters"`
	}
	if err := json.Unmarshal(response, &wire); err != nil || len(wire.Items) != 1 || len(wire.ModelFilters) != len(wantFilters) {
		t.Fatalf("unexpected wallet JSON: %s (%v)", response, err)
	}
	if _, ok := wire.Items[0]["offering_id"]; ok {
		t.Fatalf("job items expose offering_id: %s", response)
	}
	for i, option := range wire.ModelFilters {
		if len(option) != 2 || option["offering_id"] != wantFilters[i].OfferingID || option["model"] != wantFilters[i].Model {
			t.Fatalf("unexpected model_filters JSON: %+v", wire.ModelFilters)
		}
	}
	// A posted response charge is visible before the original bill is matched.
	exec(`ALTER TABLE public.upstream_calls ADD COLUMN aicost_credential_ref text`)
	exec(`UPDATE public.generation_jobs SET charged_points=0.289952,refunded_points=0 WHERE id=$1`, olderMatch)
	exec(`INSERT INTO public.upstream_calls (id,job_id,sequence_no,aicost_credential_ref,reconciliation_status)
	  VALUES ('00000000-0000-4000-8000-000000000099',$1,1,'fixture','pending')`, olderMatch)
	exec(`INSERT INTO public.wallet_ledger (user_id,source_id,entry_type,delta_available,delta_reserved)
	  VALUES ($1,$2,'generation_charge',-0.289952,0)`, owner, olderMatch)
	amounts := func() map[string]*string {
		result := map[string]*string{}
		for _, item := range read(filter, "", 20).Items {
			result[item.JobID] = item.NetChargedPoints
		}
		return result
	}
	before := amounts()
	if before[olderMatch] == nil || *before[olderMatch] != "0.289952" || before[newerMatch] != nil {
		t.Fatalf("posted and unposted amounts: %+v", before)
	}
	exec(`UPDATE public.generation_jobs SET refunded_points=0.289045 WHERE id=$1`, olderMatch)
	after := amounts()
	if after[olderMatch] == nil || *after[olderMatch] != "0.000907" {
		t.Fatalf("net amount after refund: %+v", after)
	}
}
