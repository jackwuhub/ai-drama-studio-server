// read-smoke exercises read-only business projections against an EMPTY v2 database.
// Review before explicitly running READ_SMOKE_RUN=1 DATABASE_URL=... go run ./cmd/read-smoke.
// It opens no listener, makes no upstream calls and never prints credentials or SQL errors.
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
	"strings"
	"time"

	"ai-drama-studio-server/internal/activation"
	"ai-drama-studio-server/internal/adminview"
	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/httpapi"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if os.Getenv("READ_SMOKE_RUN") != "1" {
		fmt.Fprintln(os.Stderr, "read-smoke disabled: set READ_SMOKE_RUN=1 explicitly")
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err) // Stage labels only, no database/HTTP response bodies.
		os.Exit(1)
	}
	fmt.Println("read-smoke passed; all temporary identities and sessions removed; all business tables empty")
}

type identity struct{ account, id string }
type state struct {
	user, operator                   identity
	userAttempted, operatorAttempted bool
	userLogin, operatorLogin         bool
	userSession, operatorSession     string
	password                         string
}

func run() (result error) {
	stage := "configuration"
	fail := func() error { return fmt.Errorf("read-smoke failed at %s", stage) }
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return fail()
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return fail()
	}
	cfg.MinConns, cfg.MaxConns = 0, 2
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "5000"
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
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
	stage = "random identities"
	suffix, err := randomHex(12)
	if err != nil {
		return fail()
	}
	password, err := randomHex(24)
	if err != nil {
		return fail()
	}
	secret, err := randomHex(48)
	if err != nil {
		return fail()
	}
	s := state{user: identity{account: "ru_" + suffix}, operator: identity{account: "ro_" + suffix}, password: password}
	stage = "random account absence"
	var occupied bool
	if err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.users WHERE account_normalized=lower($1)) OR EXISTS(SELECT 1 FROM public.operators WHERE account_normalized=lower($2))`, s.user.account, s.operator.account).Scan(&occupied); err != nil || occupied {
		return fail()
	}
	authentication, err := auth.New(pool, secret)
	if err != nil {
		stage = "router setup"
		return fail()
	}
	handler := httpapi.NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), pool.Ping, authentication, httpapi.BusinessServices{
		Jobs: jobs.New(pool), Wallet: wallet.NewService(pool), AdminViews: adminview.New(pool),
		Keys: apikey.New(pool), Activation: activation.New(pool),
		PublicModels: models.NewPublicStore(pool), Catalog: models.NewCatalogStore(pool),
		// No AICost client or token: this smoke never calls an upstream service.
	})
	// Set attempted before writes: even a failed response may conceal a commit.
	// Fresh cleanup context is independent of a timed-out test context.
	defer func() {
		if !s.userAttempted && !s.operatorAttempted {
			return
		}
		cleanupCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		if cleanup(cleanupCtx, pool, &s) != nil {
			result = errors.Join(result, errors.New("read-smoke cleanup failed; STOP and inspect temporary rows manually"))
			return
		}
		if emptyV2(cleanupCtx, pool) != nil {
			result = errors.Join(result, errors.New("read-smoke postflight not empty; STOP and inspect manually"))
		}
	}()
	stage = "bootstrap operator"
	s.operatorAttempted = true
	op, err := authentication.BootstrapOperator(ctx, s.operator.account, password)
	if err != nil || op.ID == "" || op.Account != s.operator.account {
		return fail()
	}
	s.operator.id = op.ID
	stage = "register user"
	s.userAttempted = true
	u, err := authentication.Register(ctx, s.user.account, password, "")
	if err != nil || u.ID == "" || u.Account != s.user.account {
		return fail()
	}
	s.user.id = u.ID
	stage = "user login"
	var userTokens auth.Tokens
	s.userLogin = true
	if call(handler, "POST", "/api/v1/auth/login", "", map[string]string{"account": s.user.account, "password": password}, 200, &userTokens) != nil || userTokens.User == nil || userTokens.User.ID != s.user.id || userTokens.AccessToken == "" {
		return fail()
	}
	principal, err := authentication.Authenticate(ctx, auth.User, userTokens.AccessToken)
	if err != nil || principal.ID != s.user.id || principal.SessionID == "" {
		return fail()
	}
	s.userSession = principal.SessionID
	stage = "operator login"
	var operatorTokens auth.Tokens
	s.operatorLogin = true
	if call(handler, "POST", "/api/v1/admin/auth/login", "", map[string]string{"account": s.operator.account, "password": password}, 200, &operatorTokens) != nil || operatorTokens.Operator == nil || operatorTokens.Operator.ID != s.operator.id || operatorTokens.AccessToken == "" {
		return fail()
	}
	principal, err = authentication.Authenticate(ctx, auth.Operator, operatorTokens.AccessToken)
	if err != nil || principal.ID != s.operator.id || principal.SessionID == "" {
		return fail()
	}
	s.operatorSession = principal.SessionID
	stage = "public models empty"
	var modelsPage struct {
		Items []json.RawMessage `json:"items"`
	}
	if call(handler, "GET", "/api/v1/models", userTokens.AccessToken, nil, 200, &modelsPage) != nil || len(modelsPage.Items) != 0 {
		return fail()
	}
	stage = "user image generations empty"
	var userJobs jobs.Page[jobs.Generation]
	if call(handler, "GET", "/api/v1/generations?type=image&limit=20", userTokens.AccessToken, nil, 200, &userJobs) != nil || len(userJobs.Items) != 0 || userJobs.NextCursor != "" {
		return fail()
	}
	stage = "simulated client rejects obsolete and malformed task cursors"
	for _, path := range []string{
		"/api/v1/generations?cursor=20",
		"/api/v1/generations?cursor=not-an-opaque-cursor",
		"/api/v1/generations?type=video&cursor=20",
	} {
		if call(handler, "GET", path, userTokens.AccessToken, nil, 422, nil) != nil ||
			call(handler, "GET", path, operatorTokens.AccessToken, nil, 401, nil) != nil {
			return fail()
		}
	}
	for _, path := range []string{
		"/api/v1/admin/generations?cursor=20",
		"/api/v1/admin/generations?status=failed&cursor=not-an-opaque-cursor",
	} {
		if call(handler, "GET", path, operatorTokens.AccessToken, nil, 422, nil) != nil ||
			call(handler, "GET", path, userTokens.AccessToken, nil, 401, nil) != nil {
			return fail()
		}
	}
	stage = "unknown generation detail"
	unknown, err := randomUUID()
	if err != nil || call(handler, "GET", "/api/v1/generations/"+unknown, userTokens.AccessToken, nil, 404, nil) != nil {
		return fail()
	}
	stage = "zero six-place consumption"
	var usage wallet.ConsumptionPage
	if call(handler, "GET", "/api/v1/wallet/consumption", userTokens.AccessToken, nil, 200, &usage) != nil || usage.AvailablePoints != "0.000000" || usage.TotalRechargedPoints != "0.000000" || usage.TotalConsumedPoints != "0.000000" || len(usage.Items) != 0 || usage.NextCursor != "" {
		return fail()
	}
	stage = "inactive activation"
	var member struct {
		Active        bool       `json:"active"`
		RedeemedCount int64      `json:"redeemed_count"`
		ExpiresAt     *time.Time `json:"expires_at"`
	}
	if call(handler, "GET", "/api/v1/me/activation", userTokens.AccessToken, nil, 200, &member) != nil || member.Active || member.ExpiresAt != nil || member.RedeemedCount != 0 {
		return fail()
	}
	stage = "operator users without secrets"
	var listed adminview.Page[adminview.User]
	raw, err := callRaw(handler, "GET", "/api/v1/admin/users", operatorTokens.AccessToken, nil, 200)
	if err != nil || json.Unmarshal(raw, &listed) != nil || len(listed.Items) != 1 || listed.Items[0].ID != s.user.id || listed.Items[0].Username != s.user.account || listed.Items[0].AvailablePoints != "0.000000" || listed.Items[0].ReservedPoints != "0.000000" || listed.NextCursor != "" || strings.Contains(string(raw), password) || strings.Contains(string(raw), "password") || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "token") {
		return fail()
	}
	stage = "operator generations empty"
	var adminJobs jobs.Page[jobs.AdminJob]
	if call(handler, "GET", "/api/v1/admin/generations", operatorTokens.AccessToken, nil, 200, &adminJobs) != nil || len(adminJobs.Items) != 0 || adminJobs.NextCursor != "" {
		return fail()
	}
	stage = "operator isolation"
	for _, path := range []string{"/api/v1/admin/users", "/api/v1/admin/generations"} {
		if call(handler, "GET", path, userTokens.AccessToken, nil, 401, nil) != nil || call(handler, "GET", path, "", nil, 401, nil) != nil {
			return fail()
		}
	}
	stage = "no result download route"
	if call(handler, "GET", "/api/v1/generations/"+unknown+"/result", userTokens.AccessToken, nil, 404, nil) != nil || call(handler, "GET", "/api/v1/generations/"+unknown+"/download", userTokens.AccessToken, nil, 404, nil) != nil {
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
func randomUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
func callRaw(h http.Handler, method, path, token string, payload any, expected int) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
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
	if rec.Code != expected {
		return nil, errors.New("unexpected HTTP status")
	}
	return rec.Body.Bytes(), nil
}
func call(h http.Handler, method, path, token string, payload any, expected int, output any) error {
	raw, err := callRaw(h, method, path, token, payload, expected)
	if err != nil {
		return err
	}
	if output != nil {
		return json.Unmarshal(raw, output)
	}
	return nil
}

// Read-only, repeatable-read verification of the entire public business-table inventory.
func emptyV2(ctx context.Context, db *pgxpool.Pool) error {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	return emptyV2Tx(ctx, tx)
}
func emptyV2Tx(ctx context.Context, tx pgx.Tx) error {
	var versions, latest, triggers int64
	if err := tx.QueryRow(ctx, `SELECT count(*),coalesce(max(version),0) FROM public.schema_migrations`).Scan(&versions, &latest); err != nil || versions != 2 || latest != 2 {
		return errors.New("schema mismatch")
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_class c ON c.oid=t.tgrelid JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relname IN ('users','operators','user_sessions','operator_sessions','wallets') AND NOT t.tgisinternal`).Scan(&triggers); err != nil || triggers != 0 {
		return errors.New("unexpected trigger")
	}
	rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relkind IN ('r','p') AND NOT c.relispartition AND c.relname <> 'schema_migrations' ORDER BY c.relname`)
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var table string
		if err = rows.Scan(&table); err != nil {
			break
		}
		tables = append(tables, table)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil || len(tables) == 0 {
		return errors.New("table inventory unavailable")
	}
	for _, table := range tables {
		var occupied bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM `+pgx.Identifier{"public", table}.Sanitize()+`)`).Scan(&occupied); err != nil || occupied {
			return errors.New("business table not empty")
		}
	}
	return nil
}

// Every DELETE requires the verified UUID AND exact random account. A missing
// result from a possibly committed write is resolved by checking that the
// account's stored password hash matches this run's random password.
func cleanup(ctx context.Context, db *pgxpool.Pool, s *state) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	resolve := func(table string, person *identity) error {
		var id, account, hash string
		err := tx.QueryRow(ctx, `SELECT id::text,account,password_hash FROM public.`+table+` WHERE account_normalized=lower($1) FOR UPDATE`, person.account).Scan(&id, &account, &hash)
		if errors.Is(err, pgx.ErrNoRows) {
			if person.id != "" {
				return errors.New("known identity missing")
			}
			return nil
		}
		if err != nil || id == "" || account != person.account || person.id != "" && person.id != id || !auth.VerifyPassword(hash, s.password) {
			return errors.New("identity mismatch")
		}
		person.id = id
		return nil
	}
	if s.userAttempted {
		if err = resolve("users", &s.user); err != nil {
			return err
		}
	}
	if s.operatorAttempted {
		if err = resolve("operators", &s.operator); err != nil {
			return err
		}
	}
	for _, item := range []struct {
		table, owner, account string
		id                    string
		attempted             bool
		known                 *string
	}{
		{"user_sessions", "user_id", s.user.account, s.user.id, s.userLogin, &s.userSession},
		{"operator_sessions", "operator_id", s.operator.account, s.operator.id, s.operatorLogin, &s.operatorSession},
	} {
		if item.id == "" {
			if *item.known != "" {
				return errors.New("orphan session")
			}
			continue
		}
		rows, e := tx.Query(ctx, `SELECT id::text FROM public.`+item.table+` WHERE `+item.owner+`=$1 FOR UPDATE`, item.id)
		if e != nil {
			return e
		}
		var ids []string
		for rows.Next() {
			var id string
			if e = rows.Scan(&id); e != nil {
				break
			}
			ids = append(ids, id)
		}
		if e == nil {
			e = rows.Err()
		}
		rows.Close()
		if e != nil || len(ids) > 1 || len(ids) > 0 && (!item.attempted || *item.known != "" && *item.known != ids[0]) || len(ids) == 0 && *item.known != "" {
			return errors.New("unexpected session")
		}
		if len(ids) == 1 {
			*item.known = ids[0]
			tag, e := tx.Exec(ctx, `DELETE FROM public.`+item.table+` t USING public.`+map[string]string{"user_sessions": "users", "operator_sessions": "operators"}[item.table]+` a WHERE t.id=$1 AND t.`+item.owner+`=a.id AND a.id=$2 AND a.account=$3 AND a.account_normalized=lower($3)`, ids[0], item.id, item.account)
			if e != nil || tag.RowsAffected() != 1 {
				return errors.New("session deletion failed")
			}
		}
	}
	if s.user.id != "" {
		var available, reserved string
		var version int64
		if err = tx.QueryRow(ctx, `SELECT available_points::text,reserved_points::text,version FROM public.wallets WHERE user_id=$1 FOR UPDATE`, s.user.id).Scan(&available, &reserved, &version); err != nil || available != "0.000000" || reserved != "0.000000" || version != 0 {
			return errors.New("unexpected wallet")
		}
		tag, e := tx.Exec(ctx, `DELETE FROM public.wallets w USING public.users u WHERE w.user_id=u.id AND u.id=$1 AND u.account=$2 AND u.account_normalized=lower($2) AND w.available_points=0 AND w.reserved_points=0 AND w.version=0`, s.user.id, s.user.account)
		if e != nil || tag.RowsAffected() != 1 {
			return errors.New("wallet deletion failed")
		}
		tag, e = tx.Exec(ctx, `DELETE FROM public.users WHERE id=$1 AND account=$2 AND account_normalized=lower($2)`, s.user.id, s.user.account)
		if e != nil || tag.RowsAffected() != 1 {
			return errors.New("user deletion failed")
		}
	}
	if s.operator.id != "" {
		tag, e := tx.Exec(ctx, `DELETE FROM public.operators WHERE id=$1 AND account=$2 AND account_normalized=lower($2) AND created_by IS NULL`, s.operator.id, s.operator.account)
		if e != nil || tag.RowsAffected() != 1 {
			return errors.New("operator deletion failed")
		}
	}
	// Fail closed: any unexpected row in any business table rolls back all deletions.
	if err = emptyV2Tx(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
