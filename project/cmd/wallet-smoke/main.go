// wallet-smoke is an opt-in, ephemeral, in-process HTTP test against an EMPTY
// version-2 database. Review this file and approve the database writes first:
// WALLET_SMOKE_RUN=1 DATABASE_URL=... go run ./cmd/wallet-smoke
// It never opens a listener, reads local configuration, or prints SQL errors.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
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

	"ai-drama-studio-server/internal/adminview"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/httpapi"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if os.Getenv("WALLET_SMOKE_RUN") != "1" {
		fmt.Fprintln(os.Stderr, "wallet-smoke disabled: set WALLET_SMOKE_RUN=1 explicitly")
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err) // Controlled stage names only, never DB/HTTP error bodies.
		os.Exit(1)
	}
	fmt.Println("wallet-smoke passed; temporary operator, user and financial rows removed")
}

type subject struct{ account, id string }
type testState struct {
	operator, user                             subject
	chargeKey, reverseKey                      string
	chargeID, reverseID                        string
	operatorAttempted, userAttempted           bool
	operatorLoginAttempted, userLoginAttempted bool
	operatorSessionID, userSessionID           string
}

func run() (result error) {
	stage := "configuration"
	fail := func() error { return fmt.Errorf("wallet-smoke failed at %s", stage) }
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
	stage = "read-only empty version-2 preflight"
	if preflight(ctx, pool) != nil {
		return fail()
	}
	stage = "random test identities"
	suffix, err := secretHex(12)
	if err != nil {
		return fail()
	}
	runID, err := randomUUID()
	if err != nil {
		return fail()
	}
	password, err := secretHex(24)
	if err != nil {
		return fail()
	}
	secret, err := secretHex(48)
	if err != nil {
		return fail()
	}
	s := testState{operator: subject{account: "wo_" + suffix}, user: subject{account: "wu_" + suffix}, chargeKey: "charge_" + runID, reverseKey: "reverse_" + runID}
	stage = "account and key absence"
	var occupied bool
	if err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators WHERE account_normalized=lower($1)) OR EXISTS(SELECT 1 FROM public.users WHERE account_normalized=lower($2)) OR EXISTS(SELECT 1 FROM public.idempotency_requests WHERE idempotency_key IN ($3,$4))`, s.operator.account, s.user.account, s.chargeKey, s.reverseKey).Scan(&occupied); err != nil || occupied {
		return fail()
	}
	authentication, err := auth.New(pool, secret)
	if err != nil {
		stage = "router setup"
		return fail()
	}
	handler := httpapi.NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), pool.Ping, authentication, httpapi.BusinessServices{Wallet: wallet.NewService(pool), AdminViews: adminview.New(pool)})
	// Set attempted BEFORE each write: a lost response can still mean a committed row.
	// Cleanup uses fresh context and resolves the random account under row locks.
	defer func() {
		if !s.operatorAttempted && !s.userAttempted {
			return
		}
		cleanupCtx, stop := context.WithTimeout(context.Background(), 25*time.Second)
		defer stop()
		if cleanup(cleanupCtx, pool, &s) != nil {
			result = errors.Join(result, errors.New("wallet-smoke cleanup failed; STOP and inspect temporary rows manually (no further deletion attempted)"))
		}
	}()
	stage = "bootstrap temporary root operator"
	s.operatorAttempted = true
	op, err := authentication.BootstrapOperator(ctx, s.operator.account, password)
	if err != nil || op.Account != s.operator.account || op.ID == "" {
		return fail()
	}
	s.operator.id = op.ID
	stage = "register temporary user"
	s.userAttempted = true
	user, err := authentication.Register(ctx, s.user.account, password, "")
	if err != nil || user.Account != s.user.account || user.ID == "" {
		return fail()
	}
	s.user.id = user.ID
	stage = "operator HTTP login"
	var admin auth.Tokens
	s.operatorLoginAttempted = true
	if call(handler, "POST", "/api/v1/admin/auth/login", "", "", map[string]string{"account": s.operator.account, "password": password}, 200, &admin) != nil || admin.Operator == nil || admin.Operator.ID != s.operator.id || admin.AccessToken == "" {
		return fail()
	}
	principal, err := authentication.Authenticate(ctx, auth.Operator, admin.AccessToken)
	if err != nil || principal.ID != s.operator.id || principal.SessionID == "" {
		return fail()
	}
	s.operatorSessionID = principal.SessionID
	stage = "user HTTP login"
	var ordinary auth.Tokens
	s.userLoginAttempted = true
	if call(handler, "POST", "/api/v1/auth/login", "", "", map[string]string{"account": s.user.account, "password": password}, 200, &ordinary) != nil || ordinary.User == nil || ordinary.User.ID != s.user.id || ordinary.AccessToken == "" {
		return fail()
	}
	principal, err = authentication.Authenticate(ctx, auth.User, ordinary.AccessToken)
	if err != nil || principal.ID != s.user.id || principal.SessionID == "" {
		return fail()
	}
	s.userSessionID = principal.SessionID
	stage = "operator user detail lookup"
	var detail adminview.User
	if call(handler, "GET", "/api/v1/admin/users/"+s.user.id, admin.AccessToken, "", nil, 200, &detail) != nil || detail.ID != s.user.id || detail.Username != s.user.account || detail.AvailablePoints != "0.000000" {
		return fail()
	}
	stage = "manual username-confirmed 1.000000 recharge"
	chargeBody := map[string]string{"username": s.user.account, "points": "1.000000", "reason": "temporary wallet smoke"}
	var charge struct {
		ID             string `json:"id"`
		UserID         string `json:"user_id"`
		Points         string `json:"points"`
		AvailableAfter string `json:"available_after"`
		Replayed       bool   `json:"replayed"`
	}
	if call(handler, "POST", "/api/v1/admin/users/"+s.user.id+"/recharge", admin.AccessToken, s.chargeKey, chargeBody, 200, &charge) != nil || charge.ID == "" || charge.UserID != s.user.id || charge.Points != "1.000000" || charge.AvailableAfter != "1.000000" || charge.Replayed {
		return fail()
	}
	s.chargeID = charge.ID
	stage = "same-key recharge replay"
	var replay struct {
		ID             string `json:"id"`
		UserID         string `json:"user_id"`
		Points         string `json:"points"`
		AvailableAfter string `json:"available_after"`
		Replayed       bool   `json:"replayed"`
	}
	if call(handler, "POST", "/api/v1/admin/users/"+s.user.id+"/recharge", admin.AccessToken, s.chargeKey, chargeBody, 200, &replay) != nil || replay.ID != charge.ID || replay.UserID != charge.UserID || replay.Points != charge.Points || replay.AvailableAfter != charge.AvailableAfter || !replay.Replayed {
		return fail()
	}
	stage = "same-key different-parameters conflict"
	if call(handler, "POST", "/api/v1/admin/users/"+s.user.id+"/recharge", admin.AccessToken, s.chargeKey, map[string]string{"username": s.user.account, "points": "2.000000", "reason": "temporary wallet smoke"}, 409, nil) != nil {
		return fail()
	}
	stage = "reverse recharge"
	reverseBody := map[string]string{"reason": "temporary wallet smoke reversal"}
	var reversal struct {
		ID                string `json:"ID"`
		RechargeID        string `json:"RechargeID"`
		RecoveredPoints   string `json:"RecoveredPoints"`
		UnrecoveredPoints string `json:"UnrecoveredPoints"`
		AvailableAfter    string `json:"AvailableAfter"`
		Replayed          bool   `json:"Replayed"`
	}
	path := "/api/v1/admin/recharges/" + charge.ID + "/reverse"
	if call(handler, "POST", path, admin.AccessToken, s.reverseKey, reverseBody, 200, &reversal) != nil || reversal.ID == "" || reversal.RechargeID != charge.ID || reversal.RecoveredPoints != "1.000000" || reversal.UnrecoveredPoints != "0.000000" || reversal.AvailableAfter != "0.000000" || reversal.Replayed {
		return fail()
	}
	s.reverseID = reversal.ID
	stage = "same-key reversal replay"
	var reversalReplay struct {
		ID                string `json:"ID"`
		RechargeID        string `json:"RechargeID"`
		RecoveredPoints   string `json:"RecoveredPoints"`
		UnrecoveredPoints string `json:"UnrecoveredPoints"`
		AvailableAfter    string `json:"AvailableAfter"`
		Replayed          bool   `json:"Replayed"`
	}
	if call(handler, "POST", path, admin.AccessToken, s.reverseKey, reverseBody, 200, &reversalReplay) != nil || reversalReplay.ID != reversal.ID || reversalReplay.RechargeID != reversal.RechargeID || reversalReplay.RecoveredPoints != reversal.RecoveredPoints || reversalReplay.UnrecoveredPoints != reversal.UnrecoveredPoints || reversalReplay.AvailableAfter != reversal.AvailableAfter || !reversalReplay.Replayed {
		return fail()
	}
	stage = "user wallet and consumption summary"
	var balance struct {
		AvailablePoints string `json:"available_points"`
		ReservedPoints  string `json:"reserved_points"`
		Version         int64  `json:"version"`
	}
	if err := call(handler, "GET", "/api/v1/wallet", ordinary.AccessToken, "", nil, 200, &balance); err != nil {
		return fmt.Errorf("%w: wallet %v", fail(), err)
	}
	if balance.AvailablePoints != "0.000000" || balance.ReservedPoints != "0.000000" || balance.Version != 2 {
		return fmt.Errorf("%w: balance mismatch available=%q reserved=%q version=%d", fail(), balance.AvailablePoints, balance.ReservedPoints, balance.Version)
	}
	var consumption wallet.ConsumptionPage
	if err := call(handler, "GET", "/api/v1/wallet/consumption", ordinary.AccessToken, "", nil, 200, &consumption); err != nil {
		return fmt.Errorf("%w: consumption %v", fail(), err)
	}
	if consumption.AvailablePoints != "0.000000" || consumption.TotalRechargedPoints != "0.000000" || consumption.TotalConsumedPoints != "0.000000" || len(consumption.Items) != 0 {
		return fmt.Errorf("%w: consumption mismatch available=%q recharged=%q consumed=%q items=%d", fail(), consumption.AvailablePoints, consumption.TotalRechargedPoints, consumption.TotalConsumedPoints, len(consumption.Items))
	}
	stage = "database wallet ledger and idempotency reconciliation"
	if verify(ctx, pool, &s) != nil {
		return fail()
	}
	return nil
}

func preflight(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var versions, latest int64
	if err = tx.QueryRow(ctx, `SELECT count(*),coalesce(max(version),0) FROM public.schema_migrations`).Scan(&versions, &latest); err != nil || versions != 2 || latest != 2 {
		return errors.New("schema mismatch")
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
		var occupied bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM `+pgx.Identifier{"public", table}.Sanitize()+`)`).Scan(&occupied); err != nil || occupied {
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
func randomUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

func storedKey(operator, operation, key string) string {
	encoded, _ := json.Marshal([]string{operator, operation, key})
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}
func call(h http.Handler, method, path, token, key string, payload any, expected int, output any) error {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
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
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != expected {
		return fmt.Errorf("unexpected HTTP status %d expected %d", rec.Code, expected)
	}
	if output != nil {
		return json.Unmarshal(rec.Body.Bytes(), output)
	}
	return nil
}

// Verify all financial rows before cleanup, including exact distinct sources
// and the two succeeded idempotency resources, not just aggregate balances.
func verify(ctx context.Context, pool *pgxpool.Pool, s *testState) error {
	var available, reserved string
	var version int64
	if err := pool.QueryRow(ctx, `SELECT available_points::text,reserved_points::text,version FROM public.wallets WHERE user_id=$1`, s.user.id).Scan(&available, &reserved, &version); err != nil || available != "0.000000" || reserved != "0.000000" || version != 2 {
		return errors.New("wallet mismatch")
	}
	for _, item := range []struct{ operation, key, id, kind string }{{"wallet.manual_recharge", s.chargeKey, s.chargeID, "recharge"}, {"wallet.recharge_reversal", s.reverseKey, s.reverseID, "recharge_reversal"}} {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.idempotency_requests WHERE actor_type='operator' AND actor_id=$1 AND operation=$2 AND idempotency_key=$3 AND status='succeeded' AND resource_type=$4 AND resource_id=$5`, s.operator.id, item.operation, item.key, item.kind, item.id).Scan(&n); err != nil || n != 1 {
			return errors.New("idempotency mismatch")
		}
	}
	var n, total int
	if err := pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE id=$2 AND points=1 AND reference_amount=1 AND source='manual_recharge' AND operator_id=$3 AND idempotency_key=$4) FROM public.recharges WHERE user_id=$1`, s.user.id, s.chargeID, s.operator.id, storedKey(s.operator.id, "wallet.manual_recharge", s.chargeKey)).Scan(&total, &n); err != nil || total != 1 || n != 1 {
		return errors.New("recharge mismatch")
	}
	if err := pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE id=$2 AND operator_id=$3 AND recovered_points=1 AND unrecovered_points=0 AND idempotency_key=$4) FROM public.recharge_reversals WHERE recharge_id=$1`, s.chargeID, s.reverseID, s.operator.id, storedKey(s.operator.id, "wallet.recharge_reversal", s.reverseKey)).Scan(&total, &n); err != nil || total != 1 || n != 1 {
		return errors.New("reversal mismatch")
	}
	if err := pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE entry_type='manual_recharge' AND source_id=$2 AND delta_available=1 AND delta_reserved=0 AND available_after=1 AND reserved_after=0),count(*) FILTER (WHERE entry_type='recharge_reversal' AND source_id=$3 AND delta_available= -1 AND delta_reserved=0 AND available_after=0 AND reserved_after=0) FROM public.wallet_ledger WHERE user_id=$1`, s.user.id, s.chargeID, s.reverseID).Scan(&total, &n, &version); err != nil || total != 2 || n != 1 || version != 1 {
		return errors.New("ledger mismatch")
	}
	return nil
}

// Fail closed: reconcile every row by account+UUID+key/resource before ANY
// DELETE. A surprising audit event or dependent row prevents the transaction.
func cleanup(ctx context.Context, pool *pgxpool.Pool, s *testState) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var auditCount int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM public.audit_events`).Scan(&auditCount); err != nil || auditCount != 0 {
		return errors.New("unknown audit events; manual review required")
	}
	resolve := func(table string, item *subject) error {
		var id, account string
		err := tx.QueryRow(ctx, `SELECT id::text,account FROM public.`+table+` WHERE account_normalized=lower($1) FOR UPDATE`, item.account).Scan(&id, &account)
		if errors.Is(err, pgx.ErrNoRows) {
			if item.id != "" {
				return errors.New("known identity missing")
			}
			return nil
		}
		if err != nil || id == "" || account != item.account || item.id != "" && item.id != id {
			return errors.New("identity mismatch")
		}
		item.id = id
		return nil
	}
	if s.operatorAttempted {
		if err = resolve("operators", &s.operator); err != nil {
			return err
		}
	}
	if s.userAttempted {
		if err = resolve("users", &s.user); err != nil {
			return err
		}
	}
	if s.user.id != "" && s.operator.id == "" {
		return errors.New("user without verified operator")
	}
	// The keys are unique to this run; recover resource IDs even when HTTP
	// returned an ambiguous result. Unknown extra keys, status or resources stop.
	if s.operator.id != "" {
		rows, e := tx.Query(ctx, `SELECT operation,idempotency_key,status,COALESCE(resource_type,''),COALESCE(resource_id::text,'') FROM public.idempotency_requests WHERE actor_type='operator' AND actor_id=$1 FOR UPDATE`, s.operator.id)
		if e != nil {
			return e
		}
		seen := map[string]bool{}
		for rows.Next() {
			var operation, key, status, kind, id string
			if e = rows.Scan(&operation, &key, &status, &kind, &id); e != nil {
				break
			}
			wantKind, wantID := "", ""
			switch {
			case operation == "wallet.manual_recharge" && key == s.chargeKey:
				wantKind = "recharge"
				wantID = s.chargeID
				if wantID == "" {
					s.chargeID = id
				}
			case operation == "wallet.recharge_reversal" && key == s.reverseKey:
				wantKind = "recharge_reversal"
				wantID = s.reverseID
				if wantID == "" {
					s.reverseID = id
				}
			default:
				e = errors.New("unknown idempotency row")
			}
			if e != nil || seen[operation] || status != "succeeded" || kind != wantKind || id == "" || wantID != "" && wantID != id {
				e = errors.New("unexpected idempotency state")
				break
			}
			seen[operation] = true
		}
		if e == nil {
			e = rows.Err()
		}
		rows.Close()
		if e != nil {
			return e
		}
	}
	// Exact scoped counts reject additions by other workflows; resource IDs
	// must derive from our own idempotency records, never from a broad owner ID.
	if s.user.id != "" {
		var count, matching int
		if err = tx.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE user_id=$1 AND id=$2 AND operator_id=$3 AND points=1 AND reference_amount=1 AND source='manual_recharge' AND idempotency_key=$4) FROM public.recharges WHERE user_id=$1 OR operator_id=$3`, s.user.id, nullableID(s.chargeID), s.operator.id, storedKey(s.operator.id, "wallet.manual_recharge", s.chargeKey)).Scan(&count, &matching); err != nil || count != matching || count > 1 || count == 1 && s.chargeID == "" {
			return errors.New("unexpected recharge")
		}
		if err = tx.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE id=$2 AND recharge_id=$1 AND operator_id=$3 AND recovered_points=1 AND unrecovered_points=0 AND idempotency_key=$4) FROM public.recharge_reversals WHERE recharge_id=$1 OR operator_id=$3`, nullableID(s.chargeID), nullableID(s.reverseID), s.operator.id, storedKey(s.operator.id, "wallet.recharge_reversal", s.reverseKey)).Scan(&count, &matching); err != nil || count != matching || count > 1 || count == 1 && s.reverseID == "" {
			return errors.New("unexpected reversal")
		}
		if err = tx.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE entry_type='manual_recharge' AND source_id=$2 AND delta_available=1),count(*) FILTER (WHERE entry_type='recharge_reversal' AND source_id=$3 AND delta_available= -1) FROM public.wallet_ledger WHERE user_id=$1`, s.user.id, nullableID(s.chargeID), nullableID(s.reverseID)).Scan(&count, &matching, &auditCount); err != nil || count != matching+auditCount || matching > 1 || auditCount > 1 {
			return errors.New("unexpected ledger")
		}
		var available, reserved string
		var version int64
		if err = tx.QueryRow(ctx, `SELECT available_points::text,reserved_points::text,version FROM public.wallets WHERE user_id=$1 FOR UPDATE`, s.user.id).Scan(&available, &reserved, &version); err != nil || reserved != "0.000000" || version != int64(count) || (count == 1 && available != "1.000000") || (count != 1 && available != "0.000000") {
			return errors.New("unexpected wallet")
		}
		if err = checkDependents(ctx, tx, s); err != nil {
			return err
		}
	}
	// Deletion order preserves restrictive foreign keys and only uses verified
	// account+UUID together with this run's resource ID or idempotency key.
	deletes := []struct {
		sql      string
		args     []any
		expected int64
	}{
		{`DELETE FROM public.idempotency_requests i USING public.operators o WHERE i.actor_type='operator' AND i.actor_id=o.id AND o.id=$1 AND o.account=$2 AND ((i.operation='wallet.manual_recharge' AND i.idempotency_key=$3 AND i.resource_id=$5) OR (i.operation='wallet.recharge_reversal' AND i.idempotency_key=$4 AND i.resource_id=$6))`, []any{s.operator.id, s.operator.account, s.chargeKey, s.reverseKey, nullableID(s.chargeID), nullableID(s.reverseID)}, -1},
		{`DELETE FROM public.wallet_ledger l USING public.users u WHERE l.user_id=u.id AND u.id=$1 AND u.account=$2 AND ((l.entry_type='manual_recharge' AND l.source_id=$3) OR (l.entry_type='recharge_reversal' AND l.source_id=$4))`, []any{s.user.id, s.user.account, nullableID(s.chargeID), nullableID(s.reverseID)}, -1},
		{`DELETE FROM public.recharge_reversals v USING public.recharges r,public.users u,public.operators o WHERE v.recharge_id=r.id AND r.user_id=u.id AND r.operator_id=o.id AND u.id=$1 AND u.account=$2 AND o.id=$3 AND o.account=$4 AND r.id=$5 AND v.id=$6`, []any{s.user.id, s.user.account, s.operator.id, s.operator.account, nullableID(s.chargeID), nullableID(s.reverseID)}, -1},
		{`DELETE FROM public.recharges r USING public.users u,public.operators o WHERE r.user_id=u.id AND r.operator_id=o.id AND u.id=$1 AND u.account=$2 AND o.id=$3 AND o.account=$4 AND r.id=$5`, []any{s.user.id, s.user.account, s.operator.id, s.operator.account, nullableID(s.chargeID)}, -1},
		{`DELETE FROM public.operator_sessions t USING public.operators o WHERE t.operator_id=o.id AND o.id=$1 AND o.account=$2 AND t.id=$3`, []any{s.operator.id, s.operator.account, nullableID(s.operatorSessionID)}, -1},
		{`DELETE FROM public.user_sessions t USING public.users u WHERE t.user_id=u.id AND u.id=$1 AND u.account=$2 AND t.id=$3`, []any{s.user.id, s.user.account, nullableID(s.userSessionID)}, -1},
		{`DELETE FROM public.wallets w USING public.users u WHERE w.user_id=u.id AND u.id=$1 AND u.account=$2 AND w.available_points=0 AND w.reserved_points=0 AND w.version BETWEEN 0 AND 2`, []any{s.user.id, s.user.account}, boolCount(s.user.id != "")},
		{`DELETE FROM public.users WHERE id=$1 AND account=$2 AND account_normalized=lower($2)`, []any{s.user.id, s.user.account}, boolCount(s.user.id != "")},
		{`DELETE FROM public.operators WHERE id=$1 AND account=$2 AND account_normalized=lower($2) AND created_by IS NULL`, []any{s.operator.id, s.operator.account}, boolCount(s.operator.id != "")},
	}
	for _, d := range deletes {
		tag, e := tx.Exec(ctx, d.sql, d.args...)
		if e != nil || d.expected >= 0 && tag.RowsAffected() != d.expected {
			return errors.New("scoped deletion failed")
		}
	}
	return tx.Commit(ctx)
}

func nullableID(id string) any {
	if id == "" {
		return nil
	}
	return id
}
func boolCount(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

// A nonempty unrelated dependent relation is never silently cascaded away.
func checkDependents(ctx context.Context, tx pgx.Tx, s *testState) error {
	for _, q := range []string{
		`SELECT EXISTS(SELECT 1 FROM public.referral_bindings WHERE invited_user_id=$1 OR inviter_user_id=$1)`,
		`SELECT EXISTS(SELECT 1 FROM public.invite_codes WHERE owner_user_id=$1)`,
		`SELECT EXISTS(SELECT 1 FROM public.api_keys WHERE user_id=$1)`,
		`SELECT EXISTS(SELECT 1 FROM public.activation_redemptions WHERE user_id=$1)`,
		`SELECT EXISTS(SELECT 1 FROM public.user_activation_entitlements WHERE user_id=$1)`,
		`SELECT EXISTS(SELECT 1 FROM public.quotes WHERE user_id=$1)`,
		`SELECT EXISTS(SELECT 1 FROM public.wallet_reservations WHERE user_id=$1)`,
		`SELECT EXISTS(SELECT 1 FROM public.generation_jobs WHERE user_id=$1)`,
	} {
		var exists bool
		if err := tx.QueryRow(ctx, q, s.user.id).Scan(&exists); err != nil || exists {
			return errors.New("unexpected user dependent row")
		}
	}
	for _, item := range []struct {
		table, owner string
		identity     subject
		attempted    bool
		id           *string
	}{
		{"user_sessions", "user_id", s.user, s.userLoginAttempted, &s.userSessionID},
		{"operator_sessions", "operator_id", s.operator, s.operatorLoginAttempted, &s.operatorSessionID},
	} {
		rows, err := tx.Query(ctx, `SELECT id::text FROM public.`+item.table+` WHERE `+item.owner+`=$1 FOR UPDATE`, item.identity.id)
		if err != nil {
			return errors.New("session inspection failed")
		}
		count := 0
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				break
			}
			count++
			if count > 1 || !item.attempted || *item.id != "" && *item.id != id {
				err = errors.New("unknown session")
				break
			}
			*item.id = id
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if err != nil || count == 0 && *item.id != "" {
			return errors.New("session mismatch")
		}
	}
	for _, q := range []string{
		`SELECT EXISTS(SELECT 1 FROM public.operators WHERE created_by=$1)`,
		`SELECT EXISTS(SELECT 1 FROM public.model_offerings WHERE created_by=$1 OR updated_by=$1)`,
		`SELECT EXISTS(SELECT 1 FROM public.model_capabilities WHERE updated_by=$1)`,
		`SELECT EXISTS(SELECT 1 FROM public.price_versions WHERE created_by=$1)`,
		`SELECT EXISTS(SELECT 1 FROM public.model_tests WHERE tested_by=$1)`,
		`SELECT EXISTS(SELECT 1 FROM public.skills WHERE created_by=$1 OR updated_by=$1)`,
		`SELECT EXISTS(SELECT 1 FROM public.skill_revisions WHERE created_by=$1)`,
		`SELECT EXISTS(SELECT 1 FROM public.activation_codes WHERE created_by=$1)`,
	} {
		var exists bool
		if err := tx.QueryRow(ctx, q, s.operator.id).Scan(&exists); err != nil || exists {
			return errors.New("unexpected operator dependent row")
		}
	}
	return nil
}
