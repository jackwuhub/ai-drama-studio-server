package jobs

import (
	"context"
	"errors"
	"os"
	"testing"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestXiaoxiaoCostTargetPostgres(t *testing.T) {
	dsn := os.Getenv("JOBS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("JOBS_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(dsn); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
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
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	const job = "90000000-0000-4000-8000-000000000001"
	const other = "90000000-0000-4000-8000-000000000002"
	exec(`CREATE TEMP TABLE generation_jobs (id uuid, upstream_request_id text, upstream_task_id text)`)
	exec(`CREATE TEMP TABLE upstream_calls (id uuid DEFAULT gen_random_uuid(), job_id uuid, sequence_no integer,
		provider text, credential_scope text, upstream_model_id text, upstream_request_id text, upstream_task_id text)`)
	exec(`INSERT INTO generation_jobs VALUES ($1,'req_1','task_1'),($2,NULL,NULL)`, job, other)
	exec(`INSERT INTO upstream_calls(job_id,sequence_no,provider,credential_scope,upstream_model_id,upstream_request_id,upstream_task_id)
		VALUES ($1,1,'xiaoxiao',$2,'frozen-model','req_1','task_1')`, job, models.XiaoxiaoCatalogScope)
	s := NewWithQueryer(pool, detailFixtureReader{tx})
	check := func(want XiaoxiaoCostTarget) {
		t.Helper()
		if got, err := s.XiaoxiaoCostTarget(ctx, job); got != want || err != nil {
			t.Fatalf("target: got %+v %v, want %+v", got, err, want)
		}
	}
	exact := XiaoxiaoCostTarget{Xiaoxiao: true, RequestID: "req_1", TaskID: "task_1", ModelID: "frozen-model"}
	check(exact)
	conflict := exact
	conflict.Conflict = true
	exec(`UPDATE generation_jobs SET upstream_request_id='wrong' WHERE id=$1`, job)
	check(conflict)
	exec(`UPDATE generation_jobs SET upstream_request_id=NULL WHERE id=$1`, job)
	check(exact)
	exec(`UPDATE upstream_calls SET upstream_task_id=NULL WHERE job_id=$1`, job)
	noTask := conflict
	noTask.TaskID = ""
	check(noTask) // A job-only task identifier must not be trusted.
	exec(`UPDATE upstream_calls SET upstream_task_id='task_1' WHERE job_id=$1`, job)
	exec(`INSERT INTO upstream_calls(job_id,sequence_no,provider,credential_scope,upstream_task_id)
		VALUES ($1,1,'xiaoxiao',$2,'task_1')`, other, models.XiaoxiaoCatalogScope)
	check(conflict)
	exec(`UPDATE upstream_calls SET credential_scope='other' WHERE job_id=$1`, other)
	check(exact)
	exec(`UPDATE upstream_calls SET job_id=$1,sequence_no=2 WHERE job_id=$2`, job, other)
	check(conflict)
	exec(`UPDATE upstream_calls SET provider='aicost' WHERE job_id=$1 AND sequence_no=1`, job)
	conflict.Xiaoxiao = false
	check(conflict)
	if _, err := s.XiaoxiaoCostTarget(ctx, "90000000-0000-4000-8000-000000000003"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing generation: %v", err)
	}
}
