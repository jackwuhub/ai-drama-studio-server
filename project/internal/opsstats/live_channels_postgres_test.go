package opsstats

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type fullQueueDB struct{ rollbackDB }

func (db fullQueueDB) QueryRow(ctx context.Context, _ string, args ...any) pgx.Row {
	return db.Tx.QueryRow(ctx, liveQueueSQL, args...)
}

func TestPostgresAllChannelLiveQueue(t *testing.T) {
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
		t.Fatalf("requires empty disposable schema: %v", err)
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("migrations: %v", err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}
	seed, err := os.ReadFile("testdata/seed.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(seed))
	all := &Service{db: rollbackDB{tx}}
	full := &Service{db: fullQueueDB{rollbackDB{tx}}}
	check := func() Queue {
		t.Helper()
		got, err := all.ReadQueue(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want, err := full.ReadQueue(ctx)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("optimized=%+v full=%+v err=%v", got, want, err)
		}
		return got
	}
	before := check()
	exec(`INSERT INTO public.model_offerings(id,upstream_model_id,display_name,capability,created_by,updated_by,channel_scope)
 SELECT md5(scope)::uuid,scope,scope,'text','00000000-0000-0000-0000-000000000002','00000000-0000-0000-0000-000000000002',scope
 FROM (VALUES ('channel:xiaoxiao'),('channel:aicost')) v(scope);
 INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,created_by)
 SELECT md5('price-'||channel_scope)::uuid,id,1,'token','{}','{}','CNY',now(),'00000000-0000-0000-0000-000000000002'
 FROM public.model_offerings WHERE channel_scope IN ('channel:xiaoxiao','channel:aicost');
 INSERT INTO public.generation_jobs(id,user_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points)
 SELECT gen_random_uuid(),'00000000-0000-0000-0000-000000000001',o.id,p.id,'text','submitting',o.channel_scope,repeat('a',64),'{}',0
 FROM public.model_offerings o JOIN public.price_versions p ON p.offering_id=o.id
 WHERE o.channel_scope IN ('channel:xiaoxiao','channel:aicost');`)
	if got := check(); got.FlowSubmitting != before.FlowSubmitting+2 {
		t.Fatalf("both channels must be counted: before=%+v after=%+v", before, got)
	}
	exec(`UPDATE public.generation_jobs SET status='succeeded',charged_points=3,completed_at=now()
 WHERE idempotency_key IN ('channel:xiaoxiao','channel:aicost');
 INSERT INTO public.wallet_ledger(id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after)
 SELECT gen_random_uuid(),user_id,'generation_charge',id,-3,0,0,0 FROM public.generation_jobs
 WHERE idempotency_key IN ('channel:xiaoxiao','channel:aicost');`)
	check()
	exec(`INSERT INTO public.upstream_calls(id,job_id,sequence_no,provider,credential_scope,upstream_model_id,status,request_fingerprint,aicost_credential_ref)
 SELECT gen_random_uuid(),id,1,'aicost','channel:aicost','test','succeeded',request_fingerprint,repeat('a',64)
 FROM public.generation_jobs WHERE idempotency_key='channel:aicost';
 UPDATE public.upstream_calls SET observed_result='{"image_cache_pending":true}'
 WHERE job_id=(SELECT id FROM public.generation_jobs WHERE idempotency_key='channel:aicost');`)
	check()
	exec(`UPDATE public.upstream_calls SET observed_result=NULL
 WHERE job_id=(SELECT id FROM public.generation_jobs WHERE idempotency_key='channel:aicost');
 UPDATE public.generation_jobs SET charged_points=0 WHERE idempotency_key='channel:aicost';`)
	if got := check(); got.FlowSettling < before.FlowSettling+1 {
		t.Fatalf("unverified AICost billing must remain in the live backlog: %+v", got)
	}
	exec(`UPDATE public.generation_jobs SET charged_points=3 WHERE idempotency_key='channel:aicost';
 INSERT INTO public.aicost_original_bills(id,call_id,job_id,request_id,provider_model,consume_quota,refund_quota,
   quota_per_unit,log_count,markup_percent,final_points,delta_points)
 SELECT md5('live-adjustment')::uuid,c.id,j.id,'fixture','test',4,0,1,1,0,4,1
 FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id
 WHERE j.idempotency_key='channel:aicost';
 INSERT INTO public.wallet_ledger(id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after)
 SELECT gen_random_uuid(),user_id,'generation_aicost_adjustment',md5('live-adjustment')::uuid,-1,0,0,0
 FROM public.generation_jobs WHERE idempotency_key='channel:aicost';`)
	check()
}
