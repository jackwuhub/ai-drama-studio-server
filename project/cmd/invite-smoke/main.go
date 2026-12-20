// invite-smoke is an opt-in, ephemeral invitation HTTP test. It never opens a listener.
// Run only after reviewing this source and separately approving writes to DATABASE_URL:
// INVITE_SMOKE_RUN=1 DATABASE_URL=... go run ./cmd/invite-smoke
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
	neturl "net/url"
	"os"
	"strings"
	"time"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/httpapi"
	"ai-drama-studio-server/internal/invitation"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if os.Getenv("INVITE_SMOKE_RUN") != "1" {
		fmt.Fprintln(os.Stderr, "invite-smoke disabled: set INVITE_SMOKE_RUN=1 explicitly")
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err) // Only controlled stage names; never SQL, DSN, credentials or invite secret.
		os.Exit(1)
	}
	fmt.Println("invite-smoke passed; all temporary identities removed")
}

type identity struct{ account, id string }

func run() (result error) {
	stage := "configuration"
	fail := func() error { return fmt.Errorf("invite-smoke failed at %s", stage) }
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
	// This runs after both cleanup defers. A successful smoke must leave every
	// public business table empty, not merely the tables used by this flow.
	defer func() {
		checkCtx, checkCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer checkCancel()
		if preflight(checkCtx, pool) != nil {
			result = errors.Join(result, errors.New("invite-smoke postflight failed; inspect temporary identities manually"))
		}
	}()
	stage = "random identities"
	upSuffix, err := secretHex(3)
	if err != nil {
		return fail()
	}
	downSuffix, err := secretHex(3)
	if err != nil {
		return fail()
	}
	down2Suffix, err := secretHex(3)
	if err != nil {
		return fail()
	}
	opSuffix, err := secretHex(3)
	if err != nil {
		return fail()
	}
	up := identity{account: "up_" + upSuffix}
	down := identity{account: "dn_" + downSuffix}
	down2 := identity{account: "dn_" + down2Suffix}
	op := identity{account: "op_" + opSuffix}
	if !auth.ValidAccount(up.account) || !auth.ValidAccount(down.account) || !auth.ValidAccount(down2.account) || !auth.ValidAccount(op.account) || up.account == down.account || up.account == down2.account || down.account == down2.account {
		return fail()
	}
	password, err := secretHex(8)
	if err != nil {
		return fail()
	}
	secret, err := secretHex(48)
	if err != nil {
		return fail()
	}
	stage = "account absence check"
	var exists bool
	if err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.users WHERE account_normalized IN (lower($1),lower($2),lower($3)))`, up.account, down.account, down2.account).Scan(&exists); err != nil || exists {
		return fail()
	}
	if err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators WHERE account_normalized=lower($1))`, op.account).Scan(&exists); err != nil || exists {
		return fail()
	}
	authentication, err := auth.New(pool, secret)
	if err != nil {
		stage = "router setup"
		return fail()
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := httpapi.NewBusinessRouter(logger, pool.Ping, authentication, httpapi.BusinessServices{Invitations: authentication.Invitations()})
	// A dispatched registration may commit even if its HTTP response is lost.
	// Cleanup resolves only the three previously absent random accounts and verifies
	// every discovered UUID before it can delete any row.
	upAttempted, downAttempted, down2Attempted := false, false, false
	codeID := ""
	defer func() {
		if !upAttempted {
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cleanupCancel()
		if cleanup(cleanupCtx, pool, up, down, downAttempted, down2, down2Attempted, codeID) != nil {
			result = errors.Join(result, errors.New("invite-smoke cleanup failed; inspect temporary identities manually"))
		}
	}()
	stage = "register upstream"
	upAttempted = true
	var upstream struct {
		User auth.Identity `json:"user"`
	}
	if call(handler, "POST", "/api/v1/auth/register", "", map[string]string{"account": up.account, "password": password}, 201, &upstream) != nil || upstream.User.Account != up.account || upstream.User.ID == "" {
		return fail()
	}
	up.id = upstream.User.ID
	stage = "login upstream"
	var login auth.Tokens
	if call(handler, "POST", "/api/v1/auth/login", "", map[string]string{"account": up.account, "password": password}, 200, &login) != nil || login.User == nil || login.User.ID != up.id || login.AccessToken == "" {
		return fail()
	}
	stage = "create invitation code"
	var code invitation.CreatedCode
	if call(handler, "POST", "/api/v1/invite-codes", login.AccessToken, map[string]string{"note": "temporary smoke test"}, 201, &code) != nil || code.ID == "" || len(code.Secret) != 6 || code.Prefix != "******" {
		return fail()
	}
	codeID = code.ID
	stage = "reject invalid invitation"
	downAttempted = true
	if call(handler, "POST", "/api/v1/auth/register", "", map[string]string{"account": down.account, "password": password, "invite_code": "inv_invalid"}, 422, nil) != nil {
		return fail()
	}
	stage = "register downstream with code"
	var downstream struct {
		User auth.Identity `json:"user"`
	}
	if call(handler, "POST", "/api/v1/auth/register", "", map[string]string{"account": down.account, "password": password, "invite_code": code.Secret}, 201, &downstream) != nil || downstream.User.Account != down.account || downstream.User.ID == "" || downstream.User.ID == up.id {
		return fail()
	}
	down.id = downstream.User.ID
	stage = "register second downstream with same code"
	down2Attempted = true
	var downstream2 struct {
		User auth.Identity `json:"user"`
	}
	if call(handler, "POST", "/api/v1/auth/register", "", map[string]string{"account": down2.account, "password": password, "invite_code": strings.ToLower(code.Secret)}, 201, &downstream2) != nil || downstream2.User.Account != down2.account || downstream2.User.ID == "" || downstream2.User.ID == up.id || downstream2.User.ID == down.id {
		return fail()
	}
	down2.id = downstream2.User.ID
	stage = "list own direct referrals first page"
	var referrals invitation.Page[invitation.Referral]
	if call(handler, "GET", "/api/v1/referrals?limit=1", login.AccessToken, nil, 200, &referrals) != nil || len(referrals.Items) != 1 || referrals.NextCursor == "" {
		return fail()
	}
	stage = "list own direct referrals last page"
	var referralsLast invitation.Page[invitation.Referral]
	if call(handler, "GET", "/api/v1/referrals?limit=1&cursor="+neturl.QueryEscape(referrals.NextCursor), login.AccessToken, nil, 200, &referralsLast) != nil || len(referralsLast.Items) != 1 || referralsLast.NextCursor != "" || !validReferralPair(referrals.Items[0], referralsLast.Items[0], down, down2) {
		return fail()
	}
	stage = "bootstrap temporary operator"
	// Bootstrap can commit even if its response is lost. Mark the attempt first;
	// the operator has its own verified, bounded cleanup transaction.
	opAttempted := true
	defer func() {
		if !opAttempted {
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cleanupCancel()
		if cleanupOperator(cleanupCtx, pool, op) != nil {
			result = errors.Join(result, errors.New("invite-smoke operator cleanup failed; inspect temporary identity manually"))
		}
	}()
	operator, err := authentication.BootstrapOperator(ctx, op.account, password)
	if err != nil || operator.ID == "" || operator.Account != op.account {
		return fail()
	}
	op.id = operator.ID
	stage = "login temporary operator"
	var opLogin auth.Tokens
	if call(handler, "POST", "/api/v1/admin/auth/login", "", map[string]string{"account": op.account, "password": password}, 200, &opLogin) != nil || opLogin.Operator == nil || opLogin.Operator.ID != op.id || opLogin.AccessToken == "" {
		return fail()
	}
	firstBound, secondBound := referrals.Items[0].BoundAt.UTC(), referralsLast.Items[0].BoundAt.UTC()
	if secondBound.Before(firstBound) {
		firstBound, secondBound = secondBound, firstBound
	}
	from, to := firstBound.Add(-time.Second).Format(time.RFC3339Nano), secondBound.Add(time.Second).Format(time.RFC3339Nano)
	base := "/api/v1/admin/referrals?upstream_username=" + neturl.QueryEscape(up.account)
	filtered := base + "&from=" + neturl.QueryEscape(from) + "&to=" + neturl.QueryEscape(to) + "&limit=1"
	stage = "operator direct referral first page"
	var adminPage invitation.Page[invitation.AdminReferral]
	if call(handler, "GET", filtered, opLogin.AccessToken, nil, 200, &adminPage) != nil || len(adminPage.Items) != 1 || adminPage.NextCursor == "" {
		return fail()
	}
	stage = "operator direct referral last page"
	var adminLast invitation.Page[invitation.AdminReferral]
	if call(handler, "GET", filtered+"&cursor="+neturl.QueryEscape(adminPage.NextCursor), opLogin.AccessToken, nil, 200, &adminLast) != nil || len(adminLast.Items) != 1 || adminLast.NextCursor != "" || !validAdminReferralPair(adminPage.Items[0], adminLast.Items[0], up, down, down2) || !adminPage.Items[0].BoundAt.Equal(referrals.Items[0].BoundAt) || !adminLast.Items[0].BoundAt.Equal(referralsLast.Items[0].BoundAt) || adminPage.Items[0].DownstreamUserID != referrals.Items[0].UserID || adminLast.Items[0].DownstreamUserID != referralsLast.Items[0].UserID {
		return fail()
	}
	stage = "reject operator cursor on own referrals"
	if call(handler, "GET", "/api/v1/referrals?limit=1&cursor="+neturl.QueryEscape(adminPage.NextCursor), login.AccessToken, nil, 422, nil) != nil {
		return fail()
	}
	stage = "reject own referral cursor on operator projection"
	if call(handler, "GET", filtered+"&cursor="+neturl.QueryEscape(referrals.NextCursor), opLogin.AccessToken, nil, 422, nil) != nil {
		return fail()
	}
	stage = "reject changed operator cursor time window"
	if call(handler, "GET", base+"&from="+neturl.QueryEscape(firstBound.Format(time.RFC3339Nano))+"&to="+neturl.QueryEscape(to)+"&limit=1&cursor="+neturl.QueryEscape(adminPage.NextCursor), opLogin.AccessToken, nil, 422, nil) != nil {
		return fail()
	}
	stage = "reject changed operator cursor account"
	if call(handler, "GET", "/api/v1/admin/referrals?upstream_username="+neturl.QueryEscape(down.account)+"&from="+neturl.QueryEscape(from)+"&to="+neturl.QueryEscape(to)+"&limit=1&cursor="+neturl.QueryEscape(adminPage.NextCursor), opLogin.AccessToken, nil, 422, nil) != nil {
		return fail()
	}
	stage = "operator empty time window"
	var emptyPage invitation.Page[invitation.AdminReferral]
	if call(handler, "GET", base+"&from="+neturl.QueryEscape(to)+"&to="+neturl.QueryEscape(secondBound.Add(2*time.Second).Format(time.RFC3339Nano)), opLogin.AccessToken, nil, 200, &emptyPage) != nil || len(emptyPage.Items) != 0 || emptyPage.NextCursor != "" {
		return fail()
	}
	stage = "operator reversed time window"
	if call(handler, "GET", base+"&from="+neturl.QueryEscape(to)+"&to="+neturl.QueryEscape(from), opLogin.AccessToken, nil, 422, nil) != nil {
		return fail()
	}
	stage = "reject ordinary identity on operator projection"
	if call(handler, "GET", base, login.AccessToken, nil, 401, nil) != nil {
		return fail()
	}
	stage = "reject old operator cursor"
	if call(handler, "GET", base+"&cursor=20", opLogin.AccessToken, nil, 422, nil) != nil {
		return fail()
	}
	stage = "referral cursor identity isolation"
	for _, path := range []string{"/api/v1/referrals?cursor=20", "/api/v1/admin/referrals?cursor=20"} {
		if strings.Contains(path, "/admin/") {
			if call(handler, "GET", path, login.AccessToken, nil, 401, nil) != nil {
				return fail()
			}
		} else if call(handler, "GET", path, login.AccessToken, nil, 422, nil) != nil {
			return fail()
		}
	}
	stage = "reject duplicate registration without code"
	if call(handler, "POST", "/api/v1/auth/register", "", map[string]string{"account": down.account, "password": password}, 409, nil) != nil {
		return fail()
	}
	stage = "reject duplicate registration with code"
	if call(handler, "POST", "/api/v1/auth/register", "", map[string]string{"account": down.account, "password": password, "invite_code": code.Secret}, 409, nil) != nil {
		return fail()
	}
	stage = "verify binding unchanged"
	var inviter, inviteCode string
	if err = pool.QueryRow(ctx, `SELECT inviter_user_id::text,invite_code_id::text FROM public.referral_bindings WHERE invited_user_id=$1 AND inviter_user_id=$2`, down.id, up.id).Scan(&inviter, &inviteCode); err != nil || inviter != up.id || inviteCode != code.ID {
		return fail()
	}
	if err = pool.QueryRow(ctx, `SELECT inviter_user_id::text,invite_code_id::text FROM public.referral_bindings WHERE invited_user_id=$1 AND inviter_user_id=$2`, down2.id, up.id).Scan(&inviter, &inviteCode); err != nil || inviter != up.id || inviteCode != code.ID {
		return fail()
	}
	return nil
}

func validReferralPair(a, b invitation.Referral, first, second identity) bool {
	return a.UserID != b.UserID && ((a.UserID == first.id && a.Account == first.account && b.UserID == second.id && b.Account == second.account) ||
		(a.UserID == second.id && a.Account == second.account && b.UserID == first.id && b.Account == first.account))
}

func validAdminReferralPair(a, b invitation.AdminReferral, up, first, second identity) bool {
	return a.UpstreamUserID == up.id && b.UpstreamUserID == up.id && a.UpstreamAccount == up.account && b.UpstreamAccount == up.account &&
		validReferralPair(invitation.Referral{UserID: a.DownstreamUserID, Account: a.DownstreamAccount}, invitation.Referral{UserID: b.DownstreamUserID, Account: b.DownstreamAccount}, first, second)
}

// An isolated read-only snapshot refuses any pre-existing public business rows,
// including rows in tables not explicitly involved in the invitation flow.
func preflight(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var versions, latest int64
	if err = tx.QueryRow(ctx, `SELECT count(*),coalesce(max(version),0) FROM public.schema_migrations`).Scan(&versions, &latest); err != nil || versions != 2 || latest != 2 {
		return errors.New("schema version mismatch")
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
		query := `SELECT EXISTS(SELECT 1 FROM ` + pgx.Identifier{"public", table}.Sanitize() + `)`
		if err = tx.QueryRow(ctx, query).Scan(&nonempty); err != nil || nonempty {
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
	record := httptest.NewRecorder()
	handler.ServeHTTP(record, req)
	if record.Code != expected {
		return errors.New("unexpected status")
	}
	if output != nil {
		return json.Unmarshal(record.Body.Bytes(), output)
	}
	return nil
}

// All cleanup statements are scoped to an account AND its verified UUID.
// Each downstream binding is removed before its user, and the upstream code
// before its owner. Unexpected additional relationships fail closed.
func cleanup(ctx context.Context, pool *pgxpool.Pool, up, down identity, downAttempted bool, down2 identity, down2Attempted bool, knownCodeID string) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	resolve := func(item *identity) (bool, error) {
		var id, account string
		err := tx.QueryRow(ctx, `SELECT id::text,account FROM public.users WHERE account_normalized=lower($1) FOR UPDATE`, item.account).Scan(&id, &account)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil || account != item.account || id == "" || item.id != "" && item.id != id {
			return false, errors.New("identity verification failed")
		}
		item.id = id
		return true, nil
	}
	upFound, err := resolve(&up)
	if err != nil {
		return err
	}
	downFound, down2Found := false, false
	if downAttempted {
		downFound, err = resolve(&down)
		if err != nil {
			return err
		}
	}
	if down2Attempted {
		down2Found, err = resolve(&down2)
		if err != nil {
			return err
		}
	}
	if (downFound || down2Found) && !upFound {
		return errors.New("upstream identity missing")
	}
	// A lost HTTP response may leave the generated code UUID unknown. Its
	// unique owner and exact smoke note still allow bounded discovery.
	var codeID string
	if upFound {
		rows, err := tx.Query(ctx, `SELECT c.id::text FROM public.invite_codes c JOIN public.users u ON u.id=c.owner_user_id WHERE u.id=$1 AND u.account=$2 AND c.note=$3 FOR UPDATE OF c`, up.id, up.account, "temporary smoke test")
		if err != nil {
			return err
		}
		for rows.Next() {
			var found string
			if err = rows.Scan(&found); err != nil || codeID != "" || found == "" || knownCodeID != "" && found != knownCodeID {
				rows.Close()
				return errors.New("invite code verification failed")
			}
			codeID = found
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		var other bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.invite_codes WHERE owner_user_id=$1 AND (id::text<>$2 OR note IS DISTINCT FROM $3))`, up.id, codeID, "temporary smoke test").Scan(&other); err != nil || other || knownCodeID != "" && codeID != knownCodeID {
			return errors.New("invite code verification failed")
		}
	}
	for i, item := range []identity{down, down2} {
		if i == 0 && !downFound || i == 1 && !down2Found {
			continue
		}
		var unexpected bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.referral_bindings WHERE invited_user_id=$1 AND (inviter_user_id<>$2 OR invite_code_id::text<>$3))`, item.id, up.id, codeID).Scan(&unexpected); err != nil || unexpected {
			return errors.New("unexpected binding")
		}
		if codeID == "" {
			continue
		}
		cmd, err := tx.Exec(ctx, `DELETE FROM public.referral_bindings r USING public.users invited,public.users inviter,public.invite_codes c WHERE r.invited_user_id=invited.id AND invited.id=$1 AND invited.account=$2 AND r.inviter_user_id=inviter.id AND inviter.id=$3 AND inviter.account=$4 AND r.invite_code_id=c.id AND c.id=$5 AND c.owner_user_id=inviter.id`, item.id, item.account, up.id, up.account, codeID)
		if err != nil || cmd.RowsAffected() > 1 {
			return errors.New("binding deletion failed")
		}
	}
	for _, item := range []identity{down, down2, up} {
		if item.id == "" {
			continue
		}
		if item.id == up.id && codeID != "" {
			cmd, err := tx.Exec(ctx, `DELETE FROM public.invite_codes c USING public.users u WHERE c.owner_user_id=u.id AND u.id=$1 AND u.account=$2 AND c.id=$3 AND c.note=$4`, item.id, item.account, codeID, "temporary smoke test")
			if err != nil || cmd.RowsAffected() != 1 {
				return errors.New("invite code deletion failed")
			}
		}
		_, err = tx.Exec(ctx, `DELETE FROM public.user_sessions s USING public.users u WHERE s.user_id=u.id AND u.id=$1 AND u.account=$2`, item.id, item.account)
		if err != nil {
			return err
		}
		cmd, err := tx.Exec(ctx, `DELETE FROM public.wallets w USING public.users u WHERE w.user_id=u.id AND u.id=$1 AND u.account=$2 AND w.available_points=0 AND w.reserved_points=0 AND w.version=0`, item.id, item.account)
		if err != nil || cmd.RowsAffected() != 1 {
			return errors.New("wallet verification failed")
		}
		cmd, err = tx.Exec(ctx, `DELETE FROM public.users WHERE id=$1 AND account=$2 AND account_normalized=lower($2)`, item.id, item.account)
		if err != nil || cmd.RowsAffected() != 1 {
			return errors.New("identity deletion failed")
		}
	}
	return tx.Commit(ctx)
}

// The bootstrap identity is never deleted by account alone. Resolve the
// previously absent random account, verify its returned UUID if known, and
// delete only its own sessions and bootstrap row in one isolated transaction.
func cleanupOperator(ctx context.Context, pool *pgxpool.Pool, op identity) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id, account string
	var createdBy *string
	err = tx.QueryRow(ctx, `SELECT id::text,account,created_by::text FROM public.operators WHERE account_normalized=lower($1) FOR UPDATE`, op.account).Scan(&id, &account, &createdBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return tx.Commit(ctx)
	}
	if err != nil || id == "" || account != op.account || createdBy != nil || op.id != "" && op.id != id {
		return errors.New("operator identity verification failed")
	}
	var unexpected bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators WHERE id<>$1)`, id).Scan(&unexpected); err != nil || unexpected {
		return errors.New("unexpected operator identity")
	}
	if _, err = tx.Exec(ctx, `DELETE FROM public.operator_sessions s USING public.operators o WHERE s.operator_id=o.id AND o.id=$1 AND o.account=$2 AND o.account_normalized=lower($2)`, id, op.account); err != nil {
		return err
	}
	cmd, err := tx.Exec(ctx, `DELETE FROM public.operators WHERE id=$1 AND account=$2 AND account_normalized=lower($2) AND created_by IS NULL`, id, op.account)
	if err != nil || cmd.RowsAffected() != 1 {
		return errors.New("operator deletion failed")
	}
	return tx.Commit(ctx)
}
