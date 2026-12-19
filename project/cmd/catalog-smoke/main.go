// catalog-smoke is an opt-in, ephemeral integration check against an EMPTY
// schema-v2 business database. It makes one read-only upstream catalog GET and
// writes only a private snapshot plus a temporary operator/session. Review the
// source before explicitly running:
// CATALOG_SMOKE_RUN=1 DATABASE_URL=... AICOST_TOKEN=... go run ./cmd/catalog-smoke
// It never opens an HTTP listener, prints credentials or exposes upstream costs.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/httpapi"
	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if os.Getenv("CATALOG_SMOKE_RUN") != "1" {
		fmt.Fprintln(os.Stderr, "catalog-smoke disabled: set CATALOG_SMOKE_RUN=1 explicitly")
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err) // Controlled labels only; never SQL, URL, token or response body.
		os.Exit(1)
	}
	fmt.Println("catalog-smoke passed; one private snapshot verified and removed; business tables empty")
}

func run() (result error) {
	stage := "configuration"
	fail := func() error { return fmt.Errorf("catalog-smoke failed at %s", stage) }
	if os.Getenv("DATABASE_URL") == "" || os.Getenv("AICOST_TOKEN") == "" {
		return fail()
	}
	upstream, err := aicost.NewFromEnv("AICOST_TOKEN")
	if err != nil {
		return fail()
	}
	cfg, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		return fail()
	}
	cfg.MinConns, cfg.MaxConns = 0, 2
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "5000"
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return fail()
	}
	defer pool.Close()
	stage = "read-only schema-v2 full-table preflight"
	if emptyDatabase(ctx, pool) != nil {
		return fail()
	}
	stage = "random operator identity"
	suffix, e1 := randomHex(12)
	password, e2 := randomHex(24)
	secret, e3 := randomHex(48)
	if e1 != nil || e2 != nil || e3 != nil {
		return fail()
	}
	account := "cat_" + suffix
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators WHERE account_normalized=lower($1))`, account).Scan(&exists); err != nil || exists {
		return fail()
	}
	authentication, err := auth.New(pool, secret)
	if err != nil {
		return fail()
	}
	handler := httpapi.NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), pool.Ping, authentication,
		httpapi.BusinessServices{Catalog: models.NewCatalogStore(pool), PublicModels: models.NewPublicStore(pool), Upstream: upstream})
	// Enable cleanup BEFORE the first write: bootstrap or sync may commit even if
	// its response is lost. A missing sync response can only be resolved when the
	// sole snapshot has our bounded timestamp/scope and no other business writes.
	bootstrapAttempted := false
	var operatorID, snapshotID string
	var syncStarted time.Time
	defer func() {
		if !bootstrapAttempted {
			return
		}
		cleanupCtx, stop := context.WithTimeout(context.Background(), 25*time.Second)
		defer stop()
		if cleanup(cleanupCtx, pool, account, operatorID, snapshotID, syncStarted) != nil {
			result = errors.Join(result, errors.New("catalog-smoke cleanup refused; inspect temporary data manually"))
		}
		if emptyDatabase(cleanupCtx, pool) != nil {
			result = errors.Join(result, errors.New("catalog-smoke final full-table preflight failed; inspect manually"))
		}
	}()
	stage = "bootstrap temporary operator"
	bootstrapAttempted = true
	op, err := authentication.BootstrapOperator(ctx, account, password)
	if err != nil || op.ID == "" || op.Account != account {
		return fail()
	}
	operatorID = op.ID
	stage = "operator login"
	var login auth.Tokens
	if call(handler, "POST", "/api/v1/admin/auth/login", "", map[string]string{"account": account, "password": password}, 200, &login) != nil || login.Operator == nil || login.Operator.ID != operatorID || login.AccessToken == "" {
		return fail()
	}
	stage = "initial operator list empty and unauthenticated isolation"
	var before struct {
		Items                  []models.CatalogSummary `json:"items"`
		PublishedAutomatically bool                    `json:"published_automatically"`
	}
	path := "/api/v1/admin/upstream/models"
	if call(handler, "GET", path, login.AccessToken, nil, 200, &before) != nil || len(before.Items) != 0 || before.PublishedAutomatically ||
		call(handler, "GET", path, "", nil, 401, nil) != nil ||
		call(handler, "GET", path, "usr_invalid", nil, 401, nil) != nil ||
		call(handler, "POST", path+"/sync", "", nil, 401, nil) != nil {
		return fail()
	}
	stage = "operator upstream GET and private snapshot sync"
	var synced struct {
		SnapshotID             string `json:"snapshot_id"`
		CatalogVersion         string `json:"catalog_version"`
		ModelCount             int    `json:"model_count"`
		PublishedAutomatically bool   `json:"published_automatically"`
	}
	syncStarted = time.Now().UTC().Add(-time.Second)
	if call(handler, "POST", path+"/sync", login.AccessToken, nil, 201, &synced) != nil || synced.SnapshotID == "" || synced.ModelCount <= 0 || synced.PublishedAutomatically {
		return fail()
	}
	snapshotID = synced.SnapshotID
	stage = "operator-only summary and no public publication"
	var after struct {
		Items                  []models.CatalogSummary `json:"items"`
		PublishedAutomatically bool                    `json:"published_automatically"`
	}
	if call(handler, "GET", path, login.AccessToken, nil, 200, &after) != nil || len(after.Items) != 1 || after.Items[0].ID != snapshotID || after.Items[0].ModelCount != synced.ModelCount || after.PublishedAutomatically ||
		call(handler, "GET", path, "", nil, 401, nil) != nil ||
		call(handler, "GET", path, "usr_invalid", nil, 401, nil) != nil ||
		call(handler, "GET", "/api/v1/models", "", nil, 401, nil) != nil {
		return fail()
	}
	// The ordinary user HTTP endpoint requires a real user/session. This test is
	// explicitly limited to operator/session/snapshot writes, so do not create a
	// user to forge an HTTP 200. Verify the same public store's empty projection.
	public, err := (models.NewPublicStore(pool)).ListPublic(ctx, "", nil, time.Now().UTC())
	if err != nil && !errors.Is(err, models.ErrReviewUnavailable) || len(public) != 0 {
		return fail()
	}
	stage = "database snapshot and offering/price/test counts"
	if verifyState(ctx, pool, operatorID, snapshotID, synced.ModelCount, syncStarted) != nil {
		return fail()
	}
	return nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func call(h http.Handler, method, path, token string, payload any, status int, out any) error {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	req := httptest.NewRequest(method, path, body)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, req)
	if recorder.Code != status {
		return errors.New("unexpected HTTP status")
	}
	if out != nil {
		decoder := json.NewDecoder(bytes.NewReader(recorder.Body.Bytes()))
		decoder.DisallowUnknownFields() // Reject leaked raw catalog, cost or token fields.
		if err := decoder.Decode(out); err != nil {
			return err
		}
		if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
			return errors.New("trailing HTTP response")
		}
	}
	return nil
}

func emptyDatabase(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var count, latest, triggers int64
	if err = tx.QueryRow(ctx, `SELECT count(*),coalesce(max(version),0) FROM public.schema_migrations`).Scan(&count, &latest); err != nil || count != 2 || latest != 2 {
		return errors.New("schema mismatch")
	}
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_class c ON c.oid=t.tgrelid JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relname IN ('operators','operator_sessions','upstream_catalog_snapshots') AND NOT t.tgisinternal`).Scan(&triggers); err != nil || triggers != 0 {
		return errors.New("unexpected trigger")
	}
	rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relkind IN ('r','p') AND NOT c.relispartition AND c.relname <> 'schema_migrations' ORDER BY c.relname`)
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		tables = append(tables, name)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(tables) == 0 {
		return errors.New("table inventory unavailable")
	}
	for _, table := range tables {
		var present bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM `+pgx.Identifier{"public", table}.Sanitize()+`)`).Scan(&present); err != nil || present {
			return errors.New("business data present or unavailable")
		}
	}
	return tx.Commit(ctx)
}

func verifyState(ctx context.Context, pool *pgxpool.Pool, operatorID, snapshotID string, count int, started time.Time) error {
	var snapshots, offerings, prices, tests, capabilities, sessions, actualModels int
	var actualID, scope, status string
	var fetched time.Time
	err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM public.upstream_catalog_snapshots),
		(SELECT count(*) FROM public.model_offerings), (SELECT count(*) FROM public.price_versions),
		(SELECT count(*) FROM public.model_tests), (SELECT count(*) FROM public.model_capabilities),
		(SELECT count(*) FROM public.operator_sessions WHERE operator_id=$1),
		s.id::text,s.source_scope,s.fetch_status,jsonb_array_length(s.payload->'data'->'models'),s.fetched_at
		FROM public.upstream_catalog_snapshots s WHERE s.id=$2`, operatorID, snapshotID).
		Scan(&snapshots, &offerings, &prices, &tests, &capabilities, &sessions, &actualID, &scope, &status, &actualModels, &fetched)
	if err != nil || snapshots != 1 || offerings != 0 || prices != 0 || tests != 0 || capabilities != 0 || sessions != 1 || actualID != snapshotID || scope != "primary-token" || status != "succeeded" || actualModels != count || fetched.Before(started) {
		return errors.New("unexpected persisted state")
	}
	return nil
}

func cleanup(ctx context.Context, pool *pgxpool.Pool, account, expectedOperatorID, expectedSnapshotID string, started time.Time) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var operatorID, actualAccount, state string
	err = tx.QueryRow(ctx, `SELECT id::text,account,status FROM public.operators WHERE account_normalized=lower($1) FOR UPDATE`, account).Scan(&operatorID, &actualAccount, &state)
	if errors.Is(err, pgx.ErrNoRows) {
		if expectedOperatorID != "" || !started.IsZero() {
			return errors.New("temporary operator absent")
		}
		return tx.Commit(ctx)
	}
	if err != nil || operatorID == "" || actualAccount != account || state != "active" || expectedOperatorID != "" && operatorID != expectedOperatorID {
		return errors.New("operator ownership mismatch")
	}
	var snapshots int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM public.upstream_catalog_snapshots`).Scan(&snapshots); err != nil || snapshots > 1 || (started.IsZero() && snapshots != 0) || (expectedSnapshotID != "" && snapshots != 1) {
		return errors.New("unexpected snapshots")
	}
	if snapshots == 1 {
		var snapshotID, scope, status string
		var fetched time.Time
		var modelCount int
		if err = tx.QueryRow(ctx, `SELECT id::text,source_scope,fetch_status,fetched_at,jsonb_array_length(payload->'data'->'models') FROM public.upstream_catalog_snapshots FOR UPDATE`).Scan(&snapshotID, &scope, &status, &fetched, &modelCount); err != nil || snapshotID == "" || expectedSnapshotID != "" && snapshotID != expectedSnapshotID || scope != "primary-token" || status != "succeeded" || modelCount <= 0 || fetched.Before(started) {
			return errors.New("snapshot ownership mismatch")
		}
		// Before removing anything, fail closed on every unexpected business row.
		if err = onlyExpectedRows(ctx, tx, operatorID, snapshotID); err != nil {
			return err
		}
		command, e := tx.Exec(ctx, `DELETE FROM public.upstream_catalog_snapshots WHERE id=$1 AND source_scope='primary-token' AND fetch_status='succeeded'`, snapshotID)
		if e != nil || command.RowsAffected() != 1 {
			return errors.New("snapshot deletion failed")
		}
	} else if err = onlyExpectedRows(ctx, tx, operatorID, ""); err != nil {
		return err
	}
	var sessionID string
	err = tx.QueryRow(ctx, `SELECT id::text FROM public.operator_sessions WHERE operator_id=$1 FOR UPDATE`, operatorID).Scan(&sessionID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if sessionID != "" {
		command, e := tx.Exec(ctx, `DELETE FROM public.operator_sessions WHERE id=$1 AND operator_id=$2`, sessionID, operatorID)
		if e != nil || command.RowsAffected() != 1 {
			return errors.New("session deletion failed")
		}
	}
	command, e := tx.Exec(ctx, `DELETE FROM public.operators WHERE id=$1 AND account=$2 AND account_normalized=lower($2) AND created_by IS NULL AND status='active'`, operatorID, account)
	if e != nil || command.RowsAffected() != 1 {
		return errors.New("operator deletion failed")
	}
	return tx.Commit(ctx)
}

// Compare ALL public business tables, not only the expected model tables, before
// deleting. An unexpected row (even under our operator ID) aborts cleanup.
func onlyExpectedRows(ctx context.Context, tx pgx.Tx, operatorID, snapshotID string) error {
	rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relkind IN ('r','p') AND NOT c.relispartition AND c.relname <> 'schema_migrations' ORDER BY c.relname`)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		names = append(names, name)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(names) == 0 {
		return errors.New("table inventory unavailable")
	}
	for _, name := range names {
		var count int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{"public", name}.Sanitize()).Scan(&count); err != nil {
			return err
		}
		expected := 0
		switch name {
		case "operators":
			expected = 1
		case "operator_sessions":
			if count > 1 {
				return errors.New("unexpected sessions")
			}
			var foreign bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operator_sessions WHERE operator_id<>$1)`, operatorID).Scan(&foreign); err != nil || foreign {
				return errors.New("foreign session")
			}
			expected = count // login might have failed before creating its session
		case "upstream_catalog_snapshots":
			if snapshotID != "" {
				expected = 1
			}
		}
		if count != expected {
			return errors.New("unexpected business data")
		}
	}
	return nil
}
