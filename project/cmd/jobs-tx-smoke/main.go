// jobs-tx-smoke exercises SQL projections on an EMPTY v2 RDS database.
// It is disabled unless JOBS_TX_SMOKE_RUN=1 is explicitly set. Every write is
// confined to one transaction which is ALWAYS rolled back; there is no HTTP,
// upstream request, listener, migration, local PostgreSQL, or commit path.
// This checks production jobs.Service through its transaction queryer and local
// copies of the API-key job projection; it does not invoke HTTP handlers.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/jobs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if os.Getenv("JOBS_TX_SMOKE_RUN") != "1" {
		fmt.Fprintln(os.Stderr, "jobs-tx-smoke disabled: set JOBS_TX_SMOKE_RUN=1 explicitly")
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err) // Deliberately never print SQL errors, URLs, accounts or IDs.
		os.Exit(1)
	}
	fmt.Println("jobs-tx-smoke passed: SQL projections checked; transaction rolled back; postflight empty")
}

func run() error {
	stage := "configuration"
	fail := func() error { return fmt.Errorf("jobs-tx-smoke failed at %s", stage) }
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return fail()
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return fail()
	}
	cfg.MinConns, cfg.MaxConns = 0, 1
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "5000"
	cfg.ConnConfig.RuntimeParams["lock_timeout"] = "1500"
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return fail()
	}
	defer pool.Close()
	stage = "read-only v2 empty preflight"
	if emptyV2(ctx, pool) != nil {
		return fail()
	}
	stage = "random fixtures"
	userID, e1 := uuid()
	operatorID, e2 := uuid()
	offeringID, e3 := uuid()
	priceID, e4 := uuid()
	foreignID, e5 := uuid()
	keyID, eKey := uuid()
	foreignKeyID, eForeignKey := uuid()
	jobIDs := make([]string, 3)
	reservationIDs := make([]string, 3)
	for i := range jobIDs {
		jobIDs[i], err = uuid()
		if err != nil {
			return fail()
		}
		reservationIDs[i], err = uuid()
		if err != nil {
			return fail()
		}
	}
	suffix, e6 := randomHex(12)
	password, e7 := randomHex(24)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || e6 != nil || e7 != nil || eKey != nil || eForeignKey != nil {
		return fail()
	}
	// Random opaque bytes are never printed, encoded, or used as a credential.
	secretHash := make([]byte, 32)
	if _, err = rand.Read(secretHash); err != nil {
		return fail()
	}
	foreignSecretHash := make([]byte, 32)
	if _, err = rand.Read(foreignSecretHash); err != nil {
		return fail()
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return fail()
	}
	account, operatorAccount := "ju_"+suffix, "jo_"+suffix
	// Preflight is read-only. Only this transaction can see the following rows.
	stage = "begin rollback-only transaction"
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return fail()
	}
	// A fresh context is required if the test context times out. pgx releases a
	// connection on failed rollback; no path in this command calls Commit.
	defer func() {
		rollbackCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = tx.Rollback(rollbackCtx)
	}()
	stage = "transaction schema and empty guard"
	if emptyV2Tx(ctx, tx) != nil {
		return fail()
	}
	stage = "insert isolated zero-point fixtures"
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES($1::uuid,$2::varchar,lower($2::varchar),$3::text)`, []any{operatorID, operatorAccount, hash}},
		{`INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES($1::uuid,$2::varchar,lower($2::varchar),$3::text)`, []any{userID, account, hash}},
		{`INSERT INTO public.api_keys(id,user_id,alias,key_prefix,secret_hash,points_limit,status,revoked_at) VALUES($1,$2,'Smoke revoked key',$3,$4,0,'revoked',clock_timestamp())`, []any{keyID, userID, "synthetic_" + suffix[:8], secretHash}},
		{`INSERT INTO public.api_keys(id,user_id,alias,key_prefix,secret_hash,points_limit,status,revoked_at) VALUES($1,$2,'Smoke scoped cursor key',$3,$4,0,'revoked',clock_timestamp())`, []any{foreignKeyID, userID, "synthetic_" + suffix[8:16], foreignSecretHash}},
		{`INSERT INTO public.model_offerings(id,public_model_id,upstream_model_id,display_name,capability,status,created_by,updated_by) VALUES($1,$2,$3,$4,'image_generation','draft',$5,$5)`, []any{offeringID, "test_" + suffix, "never_called_" + suffix, "Transaction smoke", operatorID}},
		{`INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,currency_or_unit,effective_at,created_by) VALUES($1,$2,1,'request','{}'::jsonb,'points',clock_timestamp(),$3)`, []any{priceID, offeringID, operatorID}},
	} {
		if _, err = tx.Exec(ctx, statement.sql, statement.args...); err != nil {
			return fail()
		}
	}
	// Equal timestamps force a UUID tie-breaker; explicit order independent of
	// generated UUIDs. All reservations are released with amount zero. Jobs are
	// failed and never submitted, so no worker, quote, wallet or upstream calls.
	if jobIDs[0] < jobIDs[1] {
		jobIDs[0], jobIDs[1] = jobIDs[1], jobIDs[0]
		reservationIDs[0], reservationIDs[1] = reservationIDs[1], reservationIDs[0]
	}
	tie := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	older := tie.Add(-time.Second)
	capabilities := []string{"image_generation", "image_edit", "video_generation"}
	for i := range jobIDs {
		created := older
		if i < 2 {
			created = tie
		}
		if _, err = tx.Exec(ctx, `INSERT INTO public.wallet_reservations(id,user_id,amount,status,released_at) VALUES($1,$2,0,'released',clock_timestamp())`, reservationIDs[i], userID); err != nil {
			return fail()
		}
		var attributedKey any
		if i < 2 {
			attributedKey = keyID
		}
		if _, err = tx.Exec(ctx, `INSERT INTO public.generation_jobs(id,user_id,api_key_id,reservation_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points,completed_at,created_at,updated_at)
			VALUES($1,$2,$3,$4,$5,$6,$7,'failed',$8,$9,'{}'::jsonb,0,clock_timestamp(),$10,$10)`, jobIDs[i], userID, attributedKey, reservationIDs[i], offeringID, priceID, capabilities[i], "smoke_"+jobIDs[i], makeFingerprint(i), created); err != nil {
			return fail()
		}
	}
	stage = "revoked key owner scope and safe summary projection"
	var ownsKey bool
	if err = tx.QueryRow(ctx, keyOwnerSQL, userID, keyID).Scan(&ownsKey); err != nil || !ownsKey {
		return fail()
	}
	if err = tx.QueryRow(ctx, keyOwnerSQL, foreignID, keyID).Scan(&ownsKey); err != nil || ownsKey {
		return fail()
	}
	if err = tx.QueryRow(ctx, keyOwnerSQL, userID, foreignKeyID).Scan(&ownsKey); err != nil || !ownsKey {
		return fail()
	}
	if got, e := keySummaryIDs(ctx, tx, userID, keyID, nil, nil, 1); e != nil || !same(got, jobIDs[:1]) {
		return fail()
	}
	if got, e := keySummaryIDs(ctx, tx, userID, keyID, &tie, &jobIDs[0], 2); e != nil || !same(got, jobIDs[1:2]) {
		return fail()
	}
	if got, e := keySummaryIDs(ctx, tx, userID, keyID, &tie, &jobIDs[1], 2); e != nil || len(got) != 0 {
		return fail()
	}
	if got, e := keySummaryIDs(ctx, tx, foreignID, keyID, nil, nil, 4); e != nil || len(got) != 0 {
		return fail()
	}
	if got, e := keySummaryIDs(ctx, tx, userID, foreignKeyID, nil, nil, 4); e != nil || len(got) != 0 {
		return fail()
	}
	stage = "production revoked key job summaries and scoped pagination"
	keyProduction := apikey.NewWithJobQueryer(pool, tx)
	keyFirst, err := keyProduction.JobSummaries(ctx, userID, keyID, "", 1)
	if err != nil || len(keyFirst.Items) != 1 || keyFirst.Items[0].ID != jobIDs[0] || keyFirst.NextCursor == "" {
		return fail()
	}
	keyNext, err := keyProduction.JobSummaries(ctx, userID, keyID, keyFirst.NextCursor, 1)
	if err != nil || len(keyNext.Items) != 1 || keyNext.Items[0].ID != jobIDs[1] || keyNext.NextCursor != "" {
		return fail()
	}
	if _, err = keyProduction.JobSummaries(ctx, foreignID, keyID, "", 1); !errors.Is(err, apikey.ErrNotFound) {
		return fail()
	}
	if otherKey, e := keyProduction.JobSummaries(ctx, userID, foreignKeyID, "", 1); e != nil || len(otherKey.Items) != 0 || otherKey.NextCursor != "" {
		return fail()
	}
	if _, err = keyProduction.JobSummaries(ctx, userID, foreignKeyID, keyFirst.NextCursor, 1); !errors.Is(err, apikey.ErrInvalid) {
		return fail()
	}
	if _, err = keyProduction.JobSummaries(ctx, foreignID, keyID, keyFirst.NextCursor, 1); !errors.Is(err, apikey.ErrNotFound) {
		return fail()
	}
	stage = "owner detail and filter predicates"
	production := jobs.NewWithQueryer(pool, tx)
	userFilter := jobs.UserFilter{Type: "image", Status: "failed"}
	ownerPage, err := production.UserList(ctx, userID, userFilter, "", 1)
	if err != nil || len(ownerPage.Items) != 1 || ownerPage.Items[0].ID != jobIDs[0] || ownerPage.NextCursor == "" || ownerPage.StatusCounts["failed"] != 2 {
		return fail()
	}
	secondPage, err := production.UserList(ctx, userID, userFilter, ownerPage.NextCursor, 1)
	if err != nil || len(secondPage.Items) != 1 || secondPage.Items[0].ID != jobIDs[1] || secondPage.NextCursor != "" || secondPage.StatusCounts["failed"] != 2 {
		return fail()
	}
	noSuccess, err := production.UserList(ctx, userID, jobs.UserFilter{Type: "image", Status: "succeeded"}, "", 1)
	if err != nil || len(noSuccess.Items) != 0 || noSuccess.StatusCounts["failed"] != 2 {
		return fail()
	}
	foreignPage, err := production.UserList(ctx, foreignID, jobs.UserFilter{}, "", 2)
	if err != nil || len(foreignPage.Items) != 0 || len(foreignPage.StatusCounts) != 0 {
		return fail()
	}
	if _, err = production.UserDetail(ctx, foreignID, jobIDs[0]); !errors.Is(err, jobs.ErrNotFound) {
		return fail()
	}
	adminPage, err := production.AdminList(ctx, jobs.AdminFilter{Username: account, Status: "failed"}, "", 2)
	if err != nil || len(adminPage.Items) != 2 || adminPage.Items[0].ID != jobIDs[0] || adminPage.Items[1].ID != jobIDs[1] || adminPage.NextCursor == "" {
		return fail()
	}
	adminNext, err := production.AdminList(ctx, jobs.AdminFilter{Username: account, Status: "failed"}, adminPage.NextCursor, 2)
	if err != nil || len(adminNext.Items) != 1 || adminNext.Items[0].ID != jobIDs[2] || adminNext.NextCursor != "" || adminNext.StatusCounts["failed"] != 3 {
		return fail()
	}
	noSuccessAdmin, err := production.AdminList(ctx, jobs.AdminFilter{Username: account, Type: "video", Status: "succeeded", To: &tie}, "", 1)
	if err != nil || len(noSuccessAdmin.Items) != 0 || noSuccessAdmin.StatusCounts["failed"] != 1 {
		return fail()
	}
	if got, e := userIDs(ctx, tx, userID, "image", 4, nil, nil); e != nil || !same(got, jobIDs[:2]) {
		return fail()
	}
	if got, e := userIDs(ctx, tx, userID, "video", 4, nil, nil); e != nil || !same(got, jobIDs[2:]) {
		return fail()
	}
	if got, e := userIDs(ctx, tx, foreignID, "", 4, nil, nil); e != nil || len(got) != 0 {
		return fail()
	}
	var detail string
	if err = tx.QueryRow(ctx, userDetailSQL, jobIDs[0], userID).Scan(&detail); err != nil || detail != jobIDs[0] {
		return fail()
	}
	if err = tx.QueryRow(ctx, userDetailSQL, jobIDs[0], foreignID).Scan(&detail); !errors.Is(err, pgx.ErrNoRows) {
		return fail()
	}
	stage = "keyset tie and bounded page"
	if got, e := userIDs(ctx, tx, userID, "", 2, nil, nil); e != nil || !same(got, jobIDs[:2]) {
		return fail()
	}
	if got, e := userIDs(ctx, tx, userID, "", 2, &tie, &jobIDs[0]); e != nil || !same(got, jobIDs[1:]) {
		return fail()
	}
	stage = "admin account status time and type filters"
	if got, e := adminIDs(ctx, tx, account, "image", "failed", nil, nil, 2, nil, nil); e != nil || !same(got, jobIDs[:2]) {
		return fail()
	}
	if got, e := adminIDs(ctx, tx, account, "video", "failed", nil, nil, 2, nil, nil); e != nil || !same(got, jobIDs[2:]) {
		return fail()
	}
	if got, e := adminIDs(ctx, tx, operatorAccount, "", "", nil, nil, 5, nil, nil); e != nil || len(got) != 0 {
		return fail()
	}
	if got, e := adminIDs(ctx, tx, account, "", "succeeded", nil, nil, 5, nil, nil); e != nil || len(got) != 0 {
		return fail()
	}
	if got, e := adminIDs(ctx, tx, account, "", "failed", &tie, nil, 5, nil, nil); e != nil || !same(got, jobIDs[:2]) {
		return fail()
	}
	if got, e := adminIDs(ctx, tx, account, "", "failed", nil, &tie, 5, nil, nil); e != nil || !same(got, jobIDs[2:]) {
		return fail()
	}
	if got, e := adminIDs(ctx, tx, account, "", "", nil, nil, 2, &tie, &jobIDs[0]); e != nil || !same(got, jobIDs[1:]) {
		return fail()
	}
	stage = "delete and reinsert head within transaction"
	if tag, e := tx.Exec(ctx, `DELETE FROM public.generation_jobs WHERE id=$1 AND user_id=$2`, jobIDs[0], userID); e != nil || tag.RowsAffected() != 1 {
		return fail()
	}
	if got, e := userIDs(ctx, tx, userID, "", 4, nil, nil); e != nil || !same(got, jobIDs[1:]) {
		return fail()
	}
	if _, err = tx.Exec(ctx, `INSERT INTO public.generation_jobs(id,user_id,api_key_id,reservation_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points,completed_at,created_at,updated_at)
		VALUES($1,$2,$3,$4,$5,$6,'image_generation','failed',$7,$8,'{}'::jsonb,0,clock_timestamp(),$9,$9)`, jobIDs[0], userID, keyID, reservationIDs[0], offeringID, priceID, "smoke_"+jobIDs[0], makeFingerprint(0), tie.Add(time.Second)); err != nil {
		return fail()
	}
	if got, e := userIDs(ctx, tx, userID, "", 2, &tie, &jobIDs[0]); e != nil || !same(got, jobIDs[1:]) {
		return fail()
	}
	// Explicit rollback BEFORE a separate read-only postflight; do not defer the
	// sole rollback until after checking visibility from another transaction.
	stage = "explicit rollback"
	rollbackCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	err = tx.Rollback(rollbackCtx)
	stop()
	if err != nil {
		return fail()
	}
	stage = "read-only empty postflight"
	postCtx, postStop := context.WithTimeout(context.Background(), 12*time.Second)
	defer postStop()
	if emptyV2(postCtx, pool) != nil {
		return fail()
	}
	return nil
}

// These local SQL projections reproduce the filters/order/limit in
// internal/jobs/service.go. Selecting only IDs keeps assertions narrow; the
// production jobs.Service is also called above through its transaction queryer.
const userListSQL = `SELECT j.id::text FROM public.generation_jobs j JOIN public.model_offerings o ON o.id=j.offering_id
WHERE j.user_id=$1::uuid AND j.capability IN ('image_generation','image_edit','video_generation')
AND ($2='' OR CASE WHEN $2='image' THEN j.capability IN ('image_generation','image_edit') ELSE j.capability='video_generation' END)
AND ($4::timestamptz IS NULL OR (j.created_at,j.id)<($4::timestamptz,$5::uuid))
ORDER BY j.created_at DESC,j.id DESC LIMIT $3`

const userDetailSQL = `SELECT j.id::text FROM public.generation_jobs j JOIN public.model_offerings o ON o.id=j.offering_id
WHERE j.id=$1::uuid AND j.user_id=$2::uuid AND j.capability IN ('image_generation','image_edit','video_generation')`

const adminListSQL = `SELECT j.id::text FROM public.generation_jobs j JOIN public.users u ON u.id=j.user_id
JOIN public.model_offerings o ON o.id=j.offering_id
WHERE ($1='' OR u.account_normalized=lower($1))
AND ($2='' OR CASE WHEN $2='image' THEN j.capability IN ('image_generation','image_edit') WHEN $2='video' THEN j.capability='video_generation' ELSE j.capability='text' END)
AND ($3='' OR j.status=$3)
AND ($4::timestamptz IS NULL OR j.created_at >= $4)
AND ($5::timestamptz IS NULL OR j.created_at < $5)
AND ($7::timestamptz IS NULL OR (j.created_at,j.id)<($7::timestamptz,$8::uuid))
ORDER BY j.created_at DESC,j.id DESC LIMIT $6`

// Mirrors internal/apikey/service.go JobSummaries: no credential, parameters,
// input summary, output URL, error or upstream fields may enter this projection.
// Production JobSummaries is also called above with its tx-scoped queryer.
const keyOwnerSQL = `SELECT EXISTS(SELECT 1 FROM public.api_keys WHERE user_id=$1::uuid AND id=$2::uuid)`
const keySummarySQL = `SELECT j.id::text,m.public_model_id,j.capability,j.status,j.created_at,j.charged_points::text,j.refunded_points::text
FROM public.generation_jobs j JOIN public.model_offerings m ON m.id=j.offering_id
WHERE j.user_id=$1::uuid AND j.api_key_id=$2::uuid
AND ($3::timestamptz IS NULL OR (j.created_at,j.id)<($3::timestamptz,$4::uuid))
ORDER BY j.created_at DESC,j.id DESC LIMIT $5`

func keySummaryIDs(ctx context.Context, tx pgx.Tx, owner, key string, after *time.Time, afterID *string, limit int) ([]string, error) {
	rows, err := tx.Query(ctx, keySummarySQL, owner, key, after, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var id, model, capability, status, charged, refunded string
		var created time.Time
		if err = rows.Scan(&id, &model, &capability, &status, &created, &charged, &refunded); err != nil {
			return nil, err
		}
		if status != "failed" || charged != "0.000000" || refunded != "0.000000" || model == "" || capability == "" || created.IsZero() {
			return nil, errors.New("unsafe key summary fixture")
		}
		result = append(result, id)
	}
	return result, rows.Err()
}

func userIDs(ctx context.Context, tx pgx.Tx, owner, kind string, limit int, after *time.Time, afterID *string) ([]string, error) {
	return ids(ctx, tx, userListSQL, owner, kind, limit, after, afterID)
}
func adminIDs(ctx context.Context, tx pgx.Tx, account, kind, status string, from, to *time.Time, limit int, after *time.Time, afterID *string) ([]string, error) {
	return ids(ctx, tx, adminListSQL, account, kind, status, from, to, limit, after, afterID)
}
func ids(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]string, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		result = append(result, id)
	}
	return result, rows.Err()
}
func same(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
func uuid() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	s := hex.EncodeToString(b)
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:], nil
}
func makeFingerprint(i int) string { return fmt.Sprintf("%064x", i+1) }

// Repeatable-read, read-only inventory: refuse migration 3/4 or any occupied
// public business table, rather than risk running fixtures on real data.
func emptyV2(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	return emptyV2Tx(ctx, tx)
}
func emptyV2Tx(ctx context.Context, tx pgx.Tx) error {
	var count, latest int64
	if err := tx.QueryRow(ctx, `SELECT count(*),coalesce(max(version),0) FROM public.schema_migrations`).Scan(&count, &latest); err != nil || count != 2 || latest != 2 {
		return errors.New("schema mismatch")
	}
	var triggers int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_class c ON c.oid=t.tgrelid JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relname IN ('users','operators','api_keys','model_offerings','price_versions','wallet_reservations','generation_jobs') AND NOT t.tgisinternal`).Scan(&triggers); err != nil || triggers != 0 {
		return errors.New("unexpected business trigger")
	}
	rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relkind IN ('r','p') AND NOT c.relispartition AND c.relname <> 'schema_migrations' ORDER BY c.relname`)
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			break
		}
		tables = append(tables, name)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil || len(tables) == 0 {
		return errors.New("table inventory unavailable")
	}
	for _, name := range tables {
		var occupied bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM `+pgx.Identifier{"public", name}.Sanitize()+`)`).Scan(&occupied); err != nil || occupied {
			return errors.New("business table not empty")
		}
	}
	return nil
}
