// key-smoke is an opt-in integration check for an EMPTY schema-v2 database.
// KEY_SMOKE_RUN=1 DATABASE_URL=... go run ./cmd/key-smoke
// It opens no listener, creates no API key, invokes no paid model, and never
// prints credentials. Only its temporary user, wallet and session are removed.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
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

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/httpapi"
	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if os.Getenv("KEY_SMOKE_RUN") != "1" {
		fmt.Fprintln(os.Stderr, "key-smoke disabled: set KEY_SMOKE_RUN=1 explicitly")
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err) // Stage labels only; no DSN, SQL or HTTP body.
		os.Exit(1)
	}
	fmt.Println("key-smoke passed; no keys, usage or ledger writes; business tables empty")
}

func run() (result error) {
	stage := "configuration"
	fail := func() error { return fmt.Errorf("key-smoke failed at %s", stage) }
	if os.Getenv("DATABASE_URL") == "" {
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
	stage = "schema-v2 full-table empty preflight"
	if emptyDatabase(ctx, pool) != nil {
		return fail()
	}
	stage = "random user identity"
	suffix, e1 := randomHex(12)
	password, e2 := randomHex(24)
	secret, e3 := randomHex(48)
	keyBytes := make([]byte, 32)
	_, e4 := rand.Read(keyBytes)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
		return fail()
	}
	account := "key_" + suffix
	// Syntactically valid but never issued/persisted platform Key; it must not
	// become a user login token, nor cause a key last-used update.
	fakeKey := "ads_sk_" + base64.RawURLEncoding.EncodeToString(keyBytes)
	var exists bool
	if err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.users WHERE account_normalized=lower($1))`, account).Scan(&exists); err != nil || exists {
		return fail()
	}
	authentication, err := auth.New(pool, secret)
	if err != nil {
		return fail()
	}
	handler := httpapi.NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), pool.Ping, authentication,
		httpapi.BusinessServices{Keys: apikey.New(pool), PublicModels: models.NewPublicStore(pool)})
	registrationAttempted := false
	loginAttempted := false
	var registeredID string
	defer func() {
		if !registrationAttempted {
			return
		}
		cleanupCtx, stop := context.WithTimeout(context.Background(), 25*time.Second)
		defer stop()
		if cleanup(cleanupCtx, pool, account, registeredID, loginAttempted) != nil {
			result = errors.Join(result, errors.New("key-smoke cleanup refused; inspect temporary identity manually"))
		}
		if emptyDatabase(cleanupCtx, pool) != nil {
			result = errors.Join(result, errors.New("key-smoke final schema-v2 full-table empty check failed; inspect manually"))
		}
	}()
	stage = "register temporary user"
	registrationAttempted = true
	var registered struct {
		User auth.Identity `json:"user"`
	}
	if call(handler, "POST", "/api/v1/auth/register", "", map[string]string{"account": account, "password": password}, 201, "", &registered) != nil || registered.User.ID == "" || registered.User.Account != account {
		return fail()
	}
	registeredID = registered.User.ID
	stage = "user login"
	loginAttempted = true
	var login auth.Tokens
	if call(handler, "POST", "/api/v1/auth/login", "", map[string]string{"account": account, "password": password}, 200, "", &login) != nil || login.User == nil || login.User.ID != registeredID || login.AccessToken == "" {
		return fail()
	}
	stage = "empty public models and key list"
	var public struct {
		Items []models.PublicModel `json:"items"`
	}
	if call(handler, "GET", "/api/v1/models", login.AccessToken, nil, 200, "", &public) != nil || len(public.Items) != 0 {
		return fail()
	}
	var keys struct {
		Items []apikey.Summary `json:"items"`
	}
	if call(handler, "GET", "/api/v1/api-keys", login.AccessToken, nil, 200, "", &keys) != nil || len(keys.Items) != 0 {
		return fail()
	}
	stage = "Key job summaries require owned existing Key"
	for _, path := range []string{
		"/api/v1/api-keys/00000000-0000-4000-8000-000000000001/jobs?limit=20",
		"/api/v1/api-keys/00000000-0000-4000-8000-000000000001/jobs?cursor=20",
	} {
		if call(handler, "GET", path, login.AccessToken, nil, 404, "NOT_FOUND", nil) != nil ||
			call(handler, "GET", path, "", nil, 401, "UNAUTHORIZED", nil) != nil ||
			call(handler, "GET", path, fakeKey, nil, 401, "UNAUTHORIZED", nil) != nil {
			return fail()
		}
	}
	stage = "empty whitelist and unreviewed offering rejected"
	for _, allowed := range [][]string{{}, {"00000000-0000-4000-8000-000000000001"}} {
		code := "INVALID_INPUT"
		if len(allowed) != 0 {
			code = "MODEL_UNAVAILABLE"
		}
		if call(handler, "POST", "/api/v1/api-keys", login.AccessToken, map[string]any{
			"alias": "smoke", "allowed_offering_ids": allowed, "points_limit": "1", "expiration_mode": "permanent",
		}, 422, code, nil) != nil {
			return fail()
		}
	}
	stage = "quote GET unavailable and POST input and price rejection"
	if call(handler, "GET", "/api/v1/quotes", login.AccessToken, nil, 404, "NOT_FOUND", nil) != nil ||
		call(handler, "POST", "/api/v1/quotes", login.AccessToken, nil, 422, "INVALID_INPUT", nil) != nil ||
		call(handler, "POST", "/api/v1/quotes", login.AccessToken, map[string]any{
			"model_id": "missing-model", "parameters": map[string]any{},
		}, 422, "PRICE_UNAVAILABLE", nil) != nil {
		return fail()
	}
	stage = "platform key token cannot access user API"
	if call(handler, "GET", "/api/v1/api-keys", fakeKey, nil, 401, "UNAUTHORIZED", nil) != nil ||
		call(handler, "GET", "/api/v1/models", fakeKey, nil, 401, "UNAUTHORIZED", nil) != nil {
		return fail()
	}
	stage = "no key, allowance, ledger or usage writes"
	readTx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return fail()
	}
	checked := onlyExpectedRows(ctx, readTx, registeredID, true)
	if checked == nil {
		checked = readTx.Commit(ctx)
	} else {
		_ = readTx.Rollback(ctx)
	}
	if checked != nil {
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

// For rejected requests require BOTH exact HTTP status and machine-readable
// error code; no response payload or secret is ever included in an error.
func call(h http.Handler, method, path, token string, payload any, status int, code string, out any) error {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, body)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != status {
		return errors.New("unexpected HTTP status")
	}
	var decoded any
	decoder := json.NewDecoder(rec.Body)
	if err := decoder.Decode(&decoded); err != nil {
		return errors.New("unparseable HTTP response")
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("trailing HTTP response")
	}
	if code != "" {
		root, ok := decoded.(map[string]any)
		if !ok || len(root) != 1 {
			return errors.New("unexpected error response")
		}
		failure, ok := root["error"].(map[string]any)
		if !ok || failure["code"] != code {
			return errors.New("unexpected error code")
		}
	}
	if out != nil {
		data, err := json.Marshal(decoded)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, out); err != nil {
			return errors.New("invalid success response")
		}
	}
	return nil
}

func tableNames(ctx context.Context, tx pgx.Tx) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relkind IN ('r','p') AND NOT c.relispartition AND c.relname <> 'schema_migrations' ORDER BY c.relname`)
	if err != nil {
		return nil, err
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
		return nil, errors.New("table inventory unavailable")
	}
	return tables, nil
}

func emptyDatabase(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var versions, latest int64
	if err = tx.QueryRow(ctx, `SELECT count(*),coalesce(max(version),0) FROM public.schema_migrations`).Scan(&versions, &latest); err != nil || versions != 2 || latest != 2 {
		return errors.New("schema mismatch")
	}
	var triggers int64
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_class c ON c.oid=t.tgrelid JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relname IN ('users','wallets','user_sessions') AND NOT t.tgisinternal`).Scan(&triggers); err != nil || triggers != 0 {
		return errors.New("unexpected trigger")
	}
	tables, err := tableNames(ctx, tx)
	if err != nil {
		return err
	}
	for _, name := range tables {
		var present bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM `+pgx.Identifier{"public", name}.Sanitize()+`)`).Scan(&present); err != nil || present {
			return errors.New("business table not empty")
		}
	}
	return tx.Commit(ctx)
}

// Account and returned UUID must both match. A lost registration response may
// have committed; the random account was checked absent before the first write.
// All OTHER business tables must remain empty before any deletion is allowed.
func onlyExpectedRows(ctx context.Context, tx pgx.Tx, userID string, requireSession bool) error {
	tables, err := tableNames(ctx, tx)
	if err != nil {
		return err
	}
	for _, name := range tables {
		var count int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{"public", name}.Sanitize()).Scan(&count); err != nil {
			return err
		}
		expected := 0
		switch name {
		case "users", "wallets":
			expected = 1
		case "user_sessions":
			if requireSession {
				expected = 1
			} else if count <= 1 {
				expected = count
			}
		}
		if count != expected {
			return errors.New("unexpected business rows")
		}
	}
	var walletCount, sessionCount int
	if err = tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM public.wallets WHERE user_id=$1 AND available_points=0 AND reserved_points=0 AND version=0), (SELECT count(*) FROM public.user_sessions WHERE user_id=$1 AND revoked_at IS NULL)`, userID).Scan(&walletCount, &sessionCount); err != nil || walletCount != 1 || sessionCount > 1 || requireSession && sessionCount != 1 {
		return errors.New("unexpected user dependents")
	}
	return nil
}

func cleanup(ctx context.Context, pool *pgxpool.Pool, account, expectedID string, loginAttempted bool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id, actual string
	err = tx.QueryRow(ctx, `SELECT id::text,account FROM public.users WHERE account_normalized=lower($1) FOR UPDATE`, account).Scan(&id, &actual)
	if errors.Is(err, pgx.ErrNoRows) {
		if expectedID != "" {
			return errors.New("registered user missing")
		}
		return tx.Commit(ctx)
	}
	if err != nil || id == "" || actual != account || expectedID != "" && expectedID != id {
		return errors.New("user ownership mismatch")
	}
	if err = onlyExpectedRows(ctx, tx, id, false); err != nil {
		return err
	}
	var sessions []string
	rows, err := tx.Query(ctx, `SELECT id::text FROM public.user_sessions WHERE user_id=$1 FOR UPDATE`, id)
	if err != nil {
		return err
	}
	for rows.Next() {
		var sid string
		if err = rows.Scan(&sid); err != nil {
			break
		}
		sessions = append(sessions, sid)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil || len(sessions) > 1 || len(sessions) > 0 && !loginAttempted {
		return errors.New("session ownership mismatch")
	}
	for _, sid := range sessions {
		tag, e := tx.Exec(ctx, `DELETE FROM public.user_sessions WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL`, sid, id)
		if e != nil || tag.RowsAffected() != 1 {
			return errors.New("session deletion failed")
		}
	}
	tag, err := tx.Exec(ctx, `DELETE FROM public.wallets WHERE user_id=$1 AND available_points=0 AND reserved_points=0 AND version=0`, id)
	if err != nil || tag.RowsAffected() != 1 {
		return errors.New("wallet deletion failed")
	}
	tag, err = tx.Exec(ctx, `DELETE FROM public.users WHERE id=$1 AND account=$2 AND account_normalized=lower($2) AND status='active'`, id, account)
	if err != nil || tag.RowsAffected() != 1 {
		return errors.New("user deletion failed")
	}
	return tx.Commit(ctx)
}
