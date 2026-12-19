// operator-smoke is an opt-in, ephemeral operator HTTP test. It does not listen
// on a network port. Review its cleanup before authorizing any database writes:
// OPERATOR_SMOKE_RUN=1 DATABASE_URL=... go run ./cmd/operator-smoke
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
	if os.Getenv("OPERATOR_SMOKE_RUN") != "1" {
		fmt.Fprintln(os.Stderr, "operator-smoke disabled: set OPERATOR_SMOKE_RUN=1 explicitly")
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err) // Controlled stage labels only; never credentials or DB errors.
		os.Exit(1)
	}
	fmt.Println("operator-smoke passed; temporary operators removed")
}

type identity struct{ account, id string }

func run() (result error) {
	stage := "configuration"
	fail := func() error { return fmt.Errorf("operator-smoke failed at %s", stage) }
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
	if preflight(ctx, pool) != nil {
		return fail()
	}
	stage = "random identities"
	suffix, err := secretHex(12)
	if err != nil {
		return fail()
	}
	root := identity{account: "op_" + suffix}
	suffix, err = secretHex(12)
	if err != nil {
		return fail()
	}
	renamed := "rn_" + suffix
	suffix, err = secretHex(12)
	if err != nil {
		return fail()
	}
	child := identity{account: "ch_" + suffix}
	password, err := secretHex(24)
	if err != nil {
		return fail()
	}
	nextPassword, err := secretHex(24)
	if err != nil {
		return fail()
	}
	childPassword, err := secretHex(24)
	if err != nil {
		return fail()
	}
	secret, err := secretHex(48)
	if err != nil {
		return fail()
	}
	stage = "account absence check"
	var exists bool
	if err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators WHERE account_normalized IN (lower($1),lower($2),lower($3)))`, root.account, renamed, child.account).Scan(&exists); err != nil || exists {
		return fail()
	}
	service, err := auth.New(pool, secret)
	if err != nil {
		stage = "router setup"
		return fail()
	}
	handler := httpapi.NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), pool.Ping, service)
	// A write can commit even if its result is lost: begin cleanup before dispatch.
	bootstrapAttempted, renameAttempted, childAttempted := false, false, false
	defer func() {
		if !bootstrapAttempted {
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cleanupCancel()
		if cleanup(cleanupCtx, pool, root, renamed, child, renameAttempted, childAttempted) != nil {
			result = errors.Join(result, errors.New("operator-smoke cleanup failed; inspect temporary operators manually"))
		}
	}()
	stage = "bootstrap operator"
	bootstrapAttempted = true
	created, err := service.BootstrapOperator(ctx, root.account, password)
	if err != nil || created.ID == "" || created.Account != root.account {
		return fail()
	}
	root.id = created.ID
	stage = "operator login"
	var login auth.Tokens
	if call(handler, "POST", "/api/v1/admin/auth/login", "", map[string]string{"account": root.account, "password": password}, 200, &login) != nil || login.Operator == nil || login.Operator.ID != root.id || login.AccessToken == "" {
		return fail()
	}
	stage = "operator me"
	var me auth.Identity
	if call(handler, "GET", "/api/v1/admin/me", login.AccessToken, nil, 200, &me) != nil || me.ID != root.id || me.Account != root.account {
		return fail()
	}
	stage = "user domain isolation"
	if call(handler, "GET", "/api/v1/me", login.AccessToken, nil, 401, nil) != nil || call(handler, "POST", "/api/v1/auth/login", "", map[string]string{"account": root.account, "password": password}, 401, nil) != nil {
		return fail()
	}
	stage = "rename operator"
	renameAttempted = true
	if call(handler, "PATCH", "/api/v1/admin/me", login.AccessToken, map[string]string{"account": renamed}, 200, &me) != nil || me.ID != root.id || me.Account != renamed {
		return fail()
	}
	stage = "change operator password"
	if call(handler, "POST", "/api/v1/admin/me/change-password", login.AccessToken, map[string]string{"current_password": password, "new_password": nextPassword}, 204, nil) != nil {
		return fail()
	}
	stage = "old session and password refused"
	if call(handler, "GET", "/api/v1/admin/me", login.AccessToken, nil, 401, nil) != nil || call(handler, "POST", "/api/v1/admin/auth/login", "", map[string]string{"account": renamed, "password": password}, 401, nil) != nil {
		return fail()
	}
	stage = "new operator login"
	var current auth.Tokens
	if call(handler, "POST", "/api/v1/admin/auth/login", "", map[string]string{"account": renamed, "password": nextPassword}, 200, &current) != nil || current.Operator == nil || current.Operator.ID != root.id || current.AccessToken == "" {
		return fail()
	}
	stage = "create child operator"
	childAttempted = true
	var second auth.Identity
	if call(handler, "POST", "/api/v1/admin/operators", current.AccessToken, map[string]string{"account": child.account, "initial_password": childPassword}, 201, &second) != nil || second.ID == "" || second.ID == root.id || second.Account != child.account {
		return fail()
	}
	child.id = second.ID
	stage = "child operator login and isolation"
	var childLogin auth.Tokens
	if call(handler, "POST", "/api/v1/admin/auth/login", "", map[string]string{"account": child.account, "password": childPassword}, 200, &childLogin) != nil || childLogin.Operator == nil || childLogin.Operator.ID != child.id || childLogin.AccessToken == "" || call(handler, "GET", "/api/v1/me", childLogin.AccessToken, nil, 401, nil) != nil {
		return fail()
	}
	stage = "list operators"
	var listed struct {
		Items []auth.Identity `json:"items"`
	}
	if call(handler, "GET", "/api/v1/admin/operators", current.AccessToken, nil, 200, &listed) != nil || len(listed.Items) != 2 {
		return fail()
	}
	return nil
}

// Refuse writes unless schema is exactly v2, all public business tables are
// empty, and no runtime trigger can introduce invisible audit side effects on
// the three tables this command writes. The migrations define no such triggers.
func preflight(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var versions, latest, triggers int64
	if err = tx.QueryRow(ctx, `SELECT count(*),coalesce(max(version),0) FROM public.schema_migrations`).Scan(&versions, &latest); err != nil || versions != 2 || latest != 2 {
		return errors.New("schema version mismatch")
	}
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_class c ON c.oid=t.tgrelid JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relname IN ('operators','operator_sessions','audit_events') AND NOT t.tgisinternal`).Scan(&triggers); err != nil || triggers != 0 {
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
			rows.Close()
			return err
		}
		tables = append(tables, table)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(tables) == 0 {
		return errors.New("table inventory unavailable")
	}
	for _, table := range tables {
		var nonempty bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM `+pgx.Identifier{"public", table}.Sanitize()+`)`).Scan(&nonempty); err != nil || nonempty {
			return errors.New("business data present or unavailable")
		}
	}
	return tx.Commit(ctx)
}

func secretHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func call(handler http.Handler, method, path, token string, payload any, expected int, output any) error {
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
	handler.ServeHTTP(recorder, req)
	if recorder.Code != expected {
		return errors.New("unexpected status")
	}
	if output != nil {
		return json.Unmarshal(recorder.Body.Bytes(), output)
	}
	return nil
}

// Resolve both preflight-absent root account names to handle an uncertain rename.
// Every deletion is scoped by both the random account and its verified UUID;
// child deletion additionally proves created_by the verified root. Unexpected
// references or another operator fail closed and roll back the entire cleanup.
func cleanup(ctx context.Context, pool *pgxpool.Pool, root identity, renamed string, child identity, renameAttempted, childAttempted bool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	resolve := func(account string, expected string) (string, error) {
		var id, actual string
		err := tx.QueryRow(ctx, `SELECT id::text,account FROM public.operators WHERE account_normalized=lower($1) FOR UPDATE`, account).Scan(&id, &actual)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		if err != nil || id == "" || actual != account || expected != "" && id != expected {
			return "", errors.New("identity verification failed")
		}
		return id, nil
	}
	initialID, err := resolve(root.account, root.id)
	if err != nil {
		return err
	}
	renamedID := ""
	if renameAttempted {
		renamedID, err = resolve(renamed, root.id)
		if err != nil {
			return err
		}
	}
	if initialID != "" && renamedID != "" {
		return errors.New("ambiguous root identity")
	}
	rootID, rootAccount := initialID, root.account
	if renamedID != "" {
		rootID, rootAccount = renamedID, renamed
	}
	childID := ""
	if childAttempted {
		childID, err = resolve(child.account, child.id)
		if err != nil {
			return err
		}
	}
	if childID != "" && (rootID == "" || childID == rootID) {
		return errors.New("unexpected child identity")
	}
	if childID != "" {
		var creator string
		if err = tx.QueryRow(ctx, `SELECT created_by::text FROM public.operators WHERE id=$1 AND account=$2`, childID, child.account).Scan(&creator); err != nil || creator != rootID {
			return errors.New("child creator verification failed")
		}
	}
	for _, item := range []identity{{account: child.account, id: childID}, {account: rootAccount, id: rootID}} {
		if item.id == "" {
			continue
		}
		if _, err = tx.Exec(ctx, `DELETE FROM public.operator_sessions s USING public.operators o WHERE s.operator_id=o.id AND o.id=$1 AND o.account=$2 AND o.account_normalized=lower($2)`, item.id, item.account); err != nil {
			return err
		}
		var cmd pgconnCommandTag
		if item.id == childID {
			cmd, err = tx.Exec(ctx, `DELETE FROM public.operators WHERE id=$1 AND account=$2 AND account_normalized=lower($2) AND created_by=$3`, item.id, item.account, rootID)
		} else {
			cmd, err = tx.Exec(ctx, `DELETE FROM public.operators WHERE id=$1 AND account=$2 AND account_normalized=lower($2) AND created_by IS NULL`, item.id, item.account)
		}
		if err != nil || cmd.RowsAffected() != 1 {
			return errors.New("operator deletion failed")
		}
	}
	return tx.Commit(ctx)
}

type pgconnCommandTag interface{ RowsAffected() int64 }
