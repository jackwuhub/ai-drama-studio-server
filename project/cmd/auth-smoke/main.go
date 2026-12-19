// auth-smoke performs a deliberately opt-in, ephemeral HTTP identity smoke test.
// Run only after separately authorizing writes to the configured database:
// AUTH_SMOKE_RUN=1 DATABASE_URL=... go run ./cmd/auth-smoke
// No listener is opened; requests run through NewBusinessRouter in this process.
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

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/httpapi"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if os.Getenv("AUTH_SMOKE_RUN") != "1" {
		fmt.Fprintln(os.Stderr, "auth-smoke disabled: set AUTH_SMOKE_RUN=1 explicitly")
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err) // Errors below contain only stage labels, never SQL, DSN or secrets.
		os.Exit(1)
	}
	fmt.Println("auth-smoke passed; temporary identity removed")
}

func run() (result error) {
	stage := "configuration"
	fail := func() error { return fmt.Errorf("auth-smoke failed at %s", stage) }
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
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return fail()
	}
	defer pool.Close()
	stage = "read-only preflight"
	var versions, latest, users, operators, jobs, quotes int64
	if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM public.schema_migrations),
		(SELECT coalesce(max(version),0) FROM public.schema_migrations),
		(SELECT count(*) FROM public.users), (SELECT count(*) FROM public.operators),
		(SELECT count(*) FROM public.generation_jobs), (SELECT count(*) FROM public.quotes)`).
		Scan(&versions, &latest, &users, &operators, &jobs, &quotes); err != nil || versions != 2 || latest != 2 || users != 0 || operators != 0 || jobs != 0 || quotes != 0 {
		return fail()
	}
	stage = "random identity"
	accountSuffix, err := secretHex(12)
	if err != nil {
		return fail()
	}
	account := "smoke_" + accountSuffix
	password, err := secretHex(24)
	if err != nil {
		return fail()
	}
	nextPassword, err := secretHex(24)
	if err != nil {
		return fail()
	}
	secret, err := secretHex(48)
	if err != nil {
		return fail()
	}
	stage = "account absence check"
	var exists bool
	if err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.users WHERE account_normalized=lower($1))`, account).Scan(&exists); err != nil || exists {
		return fail()
	}
	service, err := auth.New(pool, secret)
	if err != nil {
		stage = "router setup"
		return fail()
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := httpapi.NewBusinessRouter(logger, pool.Ping, service, httpapi.BusinessServices{})
	// Once a registration was dispatched, cleanup also runs if its HTTP response is lost.
	registrationAttempted := false
	registeredID := ""
	defer func() {
		if !registrationAttempted {
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		if err := cleanup(cleanupCtx, pool, account, registeredID); err != nil {
			result = errors.Join(result, errors.New("auth-smoke cleanup failed; inspect temporary identity manually"))
		}
	}()
	stage = "register"
	registrationAttempted = true
	var registered struct {
		User auth.Identity `json:"user"`
	}
	if err := call(handler, "POST", "/api/v1/auth/register", "", map[string]string{"account": account, "password": password}, 201, &registered); err != nil {
		return fmt.Errorf("%w: %v", fail(), err)
	}
	if registered.User.Account != account || registered.User.ID == "" {
		return fail()
	}
	registeredID = registered.User.ID
	stage = "login"
	var initial auth.Tokens
	if call(handler, "POST", "/api/v1/auth/login", "", map[string]string{"account": account, "password": password}, 200, &initial) != nil || initial.User == nil || initial.User.ID != registeredID || initial.AccessToken == "" || initial.RefreshToken == "" {
		return fail()
	}
	stage = "me"
	var me auth.Identity
	if call(handler, "GET", "/api/v1/me", initial.AccessToken, nil, 200, &me) != nil || me.ID != registeredID || me.Account != account {
		return fail()
	}
	stage = "refresh"
	var refreshed auth.Tokens
	if call(handler, "POST", "/api/v1/auth/refresh", "", map[string]string{"refresh_token": initial.RefreshToken}, 200, &refreshed) != nil || refreshed.User == nil || refreshed.User.ID != registeredID || refreshed.AccessToken == "" || refreshed.RefreshToken == "" || refreshed.RefreshToken == initial.RefreshToken {
		return fail()
	}
	stage = "old session revoked after refresh"
	if call(handler, "GET", "/api/v1/me", initial.AccessToken, nil, 401, nil) != nil {
		return fail()
	}
	stage = "change password"
	if call(handler, "POST", "/api/v1/auth/change-password", refreshed.AccessToken, map[string]string{"current_password": password, "new_password": nextPassword}, 204, nil) != nil {
		return fail()
	}
	stage = "old session revoked after password change"
	if call(handler, "GET", "/api/v1/me", refreshed.AccessToken, nil, 401, nil) != nil {
		return fail()
	}
	stage = "old password refused"
	if call(handler, "POST", "/api/v1/auth/login", "", map[string]string{"account": account, "password": password}, 401, nil) != nil {
		return fail()
	}
	stage = "new password login"
	var current auth.Tokens
	if call(handler, "POST", "/api/v1/auth/login", "", map[string]string{"account": account, "password": nextPassword}, 200, &current) != nil || current.User == nil || current.User.ID != registeredID || current.AccessToken == "" || current.RefreshToken == "" {
		return fail()
	}
	stage = "logout"
	if call(handler, "POST", "/api/v1/auth/logout", current.AccessToken, map[string]string{"refresh_token": current.RefreshToken}, 204, nil) != nil {
		return fail()
	}
	stage = "logged-out session revoked"
	if call(handler, "GET", "/api/v1/me", current.AccessToken, nil, 401, nil) != nil {
		return fail()
	}
	return nil
}

func secretHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func call(handler http.Handler, method, path, token string, payload any, status int, output any) error {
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
	record := httptest.NewRecorder()
	handler.ServeHTTP(record, req)
	if record.Code != status {
		return fmt.Errorf("unexpected HTTP status %d (expected %d)", record.Code, status)
	}
	if output != nil {
		return json.Unmarshal(record.Body.Bytes(), output)
	}
	return nil
}

func cleanup(ctx context.Context, pool *pgxpool.Pool, account, expectedID string) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id, actualAccount string
	err = tx.QueryRow(ctx, `SELECT id::text, account FROM public.users WHERE account_normalized=lower($1) FOR UPDATE`, account).Scan(&id, &actualAccount)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	} // Registration never committed.
	if err != nil || actualAccount != account || id == "" || (expectedID != "" && id != expectedID) {
		return errors.New("identity verification failed")
	}
	// The only acceptable unknown ID is the one belonging to our preflight-absent,
	// cryptographically random account after a dispatched registration attempt.
	rows, err := tx.Query(ctx, `SELECT id::text FROM public.user_sessions WHERE user_id=$1`, id)
	if err != nil {
		return err
	}
	var sessions []string
	for rows.Next() {
		var sid string
		if err = rows.Scan(&sid); err != nil {
			rows.Close()
			return err
		}
		sessions = append(sessions, sid)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, sid := range sessions {
		command, err := tx.Exec(ctx, `DELETE FROM public.user_sessions WHERE id=$1 AND user_id=$2`, sid, id)
		if err != nil || command.RowsAffected() != 1 {
			return errors.New("session cleanup failed")
		}
	}
	command, err := tx.Exec(ctx, `DELETE FROM public.wallets WHERE user_id=$1 AND available_points=0 AND reserved_points=0 AND version=0`, id)
	if err != nil || command.RowsAffected() != 1 {
		return errors.New("wallet cleanup failed")
	}
	command, err = tx.Exec(ctx, `DELETE FROM public.users WHERE id=$1 AND account=$2 AND account_normalized=lower($2)`, id, account)
	if err != nil || command.RowsAffected() != 1 {
		return errors.New("identity cleanup failed")
	}
	return tx.Commit(ctx)
}
