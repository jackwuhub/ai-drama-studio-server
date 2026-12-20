// activation-smoke is an opt-in, ephemeral HTTP test against a migrated EMPTY
// business database. Review this source and authorize writes before running:
// ACTIVATION_SMOKE_RUN=1 DATABASE_URL=... go run ./cmd/activation-smoke
// It uses an in-process router and never opens a listener or prints secrets.
package main

import (
	"archive/zip"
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
	neturl "net/url"
	"os"
	"strings"
	"time"

	"ai-drama-studio-server/internal/activation"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/httpapi"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const boundOperation = "activation.code.create_for_user"
const stockOperation = "activation.code.create"

type identity struct{ account, id string }
type code struct {
	ID       string              `json:"id"`
	Code     string              `json:"code"`
	Prefix   string              `json:"prefix"`
	Duration activation.Duration `json:"duration"`
}
type redemption struct {
	ID            string              `json:"id"`
	CodeID        string              `json:"code_id"`
	Duration      activation.Duration `json:"duration"`
	UserID        string              `json:"user_id"`
	QueuePosition int                 `json:"queue_position"`
	EffectiveAt   time.Time           `json:"effective_at"`
	ExpiresAt     time.Time           `json:"expires_at"`
}

func main() {
	if os.Getenv("ACTIVATION_SMOKE_RUN") != "1" {
		fmt.Fprintln(os.Stderr, "activation-smoke disabled: set ACTIVATION_SMOKE_RUN=1 explicitly")
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err) // Controlled stage names only; no SQL, DSN or secrets.
		os.Exit(1)
	}
	fmt.Println("activation-smoke passed; temporary data removed; business tables empty")
}

func run() (result error) {
	stage := "configuration"
	fail := func() error { return fmt.Errorf("activation-smoke failed at %s", stage) }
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
	stage = "initial read-only full-database preflight"
	if preflight(ctx, pool) != nil {
		return fail()
	}
	stage = "random test identities"
	userSuffix, err := secretHex(4)
	if err != nil {
		return fail()
	}
	opSuffix, err := secretHex(4)
	if err != nil {
		return fail()
	}
	password, err := secretHex(8)
	if err != nil {
		return fail()
	}
	authSecret, err := secretHex(48)
	if err != nil {
		return fail()
	}
	boundKey, err := secretHex(20)
	if err != nil {
		return fail()
	}
	stockKey, err := secretHex(20)
	if err != nil {
		return fail()
	}
	user := identity{account: "u_" + userSuffix}
	op := identity{account: "o_" + opSuffix}
	if !auth.ValidAccount(user.account) || !auth.ValidAccount(op.account) || strings.EqualFold(user.account, op.account) {
		return fail()
	}
	stage = "account absence check"
	var exists bool
	if err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.users WHERE account_normalized=lower($1)) OR EXISTS(SELECT 1 FROM public.operators WHERE account_normalized=lower($2))`, user.account, op.account).Scan(&exists); err != nil || exists {
		return fail()
	}
	authentication, err := auth.New(pool, authSecret)
	if err != nil {
		return fail()
	}
	var activationKey [32]byte
	if _, err := rand.Read(activationKey[:]); err != nil {
		return fail()
	}
	activations, err := activation.NewWithSecret(pool, base64.StdEncoding.EncodeToString(activationKey[:]))
	if err != nil {
		return fail()
	}
	handler := httpapi.NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), pool.Ping, authentication, httpapi.BusinessServices{Activation: activations})
	// Registration/bootstrap or code creation can commit even if the response is lost.
	// Cleanup resolves only preflight-absent random identities and code IDs linked
	// to our exact idempotency keys; any unrelated child data aborts the transaction.
	bootstrapAttempted := false
	defer func() {
		if !bootstrapAttempted {
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cleanupCancel()
		if cleanup(cleanupCtx, pool, user, op, boundKey, stockKey) != nil {
			result = errors.Join(result, errors.New("activation-smoke cleanup failed; inspect temporary data manually"))
		}
		if preflight(cleanupCtx, pool) != nil {
			result = errors.Join(result, errors.New("activation-smoke final full-database preflight failed; inspect manually"))
		}
	}()
	stage = "bootstrap temporary operator"
	bootstrapAttempted = true
	operator, err := authentication.BootstrapOperator(ctx, op.account, password)
	if err != nil || operator.ID == "" || operator.Account != op.account {
		return fail()
	}
	op.id = operator.ID
	stage = "register ordinary user"
	var registered struct {
		User auth.Identity `json:"user"`
	}
	if call(handler, "POST", "/api/v1/auth/register", "", "", map[string]string{"account": user.account, "password": password}, 201, &registered) != nil || registered.User.ID == "" || registered.User.Account != user.account {
		return fail()
	}
	user.id = registered.User.ID
	stage = "administrator login"
	var adminLogin auth.Tokens
	if call(handler, "POST", "/api/v1/admin/auth/login", "", "", map[string]string{"account": op.account, "password": password}, 200, &adminLogin) != nil || adminLogin.Operator == nil || adminLogin.Operator.ID != op.id || adminLogin.AccessToken == "" {
		return fail()
	}
	stage = "ordinary user login"
	var userLogin auth.Tokens
	if call(handler, "POST", "/api/v1/auth/login", "", "", map[string]string{"account": user.account, "password": password}, 200, &userLogin) != nil || userLogin.User == nil || userLogin.User.ID != user.id || userLogin.AccessToken == "" {
		return fail()
	}
	stage = "administrator creates bound one-day code"
	var bound struct {
		Code       code       `json:"code"`
		Redemption redemption `json:"redemption"`
	}
	path := "/api/v1/admin/users/" + user.id + "/activation-codes"
	if call(handler, "POST", path, adminLogin.AccessToken, boundKey, map[string]string{"duration": "1d"}, 201, &bound) != nil || bound.Code.ID == "" || bound.Code.Code == "" || bound.Code.Duration != activation.OneDay || !validRedemption(bound.Redemption, bound.Code.ID, user.id, activation.OneDay, 1) {
		return fail()
	}
	if end, e := activation.End(bound.Redemption.EffectiveAt, activation.OneDay); e != nil || !end.Equal(bound.Redemption.ExpiresAt) {
		return fail()
	}
	stage = "same idempotency key rejects duplicate without renewal"
	if call(handler, "POST", path, adminLogin.AccessToken, boundKey, map[string]string{"duration": "1d"}, 409, nil) != nil {
		return fail()
	}
	stage = "verify one redemption after retry"
	if verifyState(ctx, pool, user.id, op.id, boundKey, stockKey, bound.Code.ID, "", bound.Redemption, redemption{}) != nil {
		return fail()
	}
	stage = "user membership and one-item history"
	if verifyMember(handler, userLogin.AccessToken, bound.Redemption.ExpiresAt, 1, []redemption{bound.Redemption}) != nil {
		return fail()
	}
	stage = "administrator creates unbound seven-day code"
	var stock code
	if call(handler, "POST", "/api/v1/admin/activation-codes", adminLogin.AccessToken, stockKey, map[string]string{"duration": "7d"}, 201, &stock) != nil || stock.ID == "" || stock.ID == bound.Code.ID || stock.Code == "" || stock.Duration != activation.SevenDays {
		return fail()
	}
	stage = "unused code inventory and Excel"
	if verifyStockExport(handler, adminLogin.AccessToken, userLogin.AccessToken, stock, true) != nil {
		return fail()
	}
	stage = "user redeems seven-day code into queue"
	var queued redemption
	if err := call(handler, "POST", "/api/v1/activation-codes/redeem", userLogin.AccessToken, "", map[string]string{"code": stock.Code}, 200, &queued); err != nil {
		return fmt.Errorf("%w: redeem %v", fail(), err)
	}
	if !validRedemption(queued, stock.ID, user.id, activation.SevenDays, 2) || !queued.EffectiveAt.Equal(bound.Redemption.ExpiresAt) {
		return fmt.Errorf("%w: queued mismatch id=%v user=%v duration=%v position=%d effective_match=%v", fail(), queued.CodeID == stock.ID, queued.UserID == user.id, queued.Duration, queued.QueuePosition, queued.EffectiveAt.Equal(bound.Redemption.ExpiresAt))
	}
	if end, e := activation.End(queued.EffectiveAt, activation.SevenDays); e != nil || !end.Equal(queued.ExpiresAt) {
		return fail()
	}
	stage = "reject repeat redemption"
	if call(handler, "POST", "/api/v1/activation-codes/redeem", userLogin.AccessToken, "", map[string]string{"code": stock.Code}, 422, nil) != nil {
		return fail()
	}
	stage = "redeemed code inventory and Excel"
	if verifyStockExport(handler, adminLogin.AccessToken, userLogin.AccessToken, stock, false) != nil {
		return fail()
	}
	stage = "verify final membership history and stored queue"
	if verifyMember(handler, userLogin.AccessToken, queued.ExpiresAt, 2, []redemption{queued, bound.Redemption}) != nil || verifyState(ctx, pool, user.id, op.id, boundKey, stockKey, bound.Code.ID, stock.ID, bound.Redemption, queued) != nil {
		return fail()
	}
	stage = "paginated activation histories and operator code inventory"
	if err := verifyPages(handler, userLogin.AccessToken, adminLogin.AccessToken, user.id, bound.Code, stock, bound.Redemption, queued); err != nil {
		return fmt.Errorf("%w: %v", fail(), err)
	}
	stage = "verify read-only pages did not change stored state"
	if verifyState(ctx, pool, user.id, op.id, boundKey, stockKey, bound.Code.ID, stock.ID, bound.Redemption, queued) != nil {
		return fail()
	}
	return nil
}

func validRedemption(r redemption, codeID, userID string, duration activation.Duration, position int) bool {
	// The ordinary-user redeem response omits user_id by design; the admin
	// binding response includes it. Never infer cross-user data from omission.
	return r.ID != "" && r.CodeID == codeID && (r.UserID == "" || r.UserID == userID) && r.Duration == duration && r.QueuePosition == position && !r.EffectiveAt.IsZero() && r.ExpiresAt.After(r.EffectiveAt)
}

func verifyMember(h http.Handler, token string, expiry time.Time, count int, expected []redemption) error {
	var member struct {
		Active        bool       `json:"active"`
		ExpiresAt     *time.Time `json:"expires_at"`
		RedeemedCount int        `json:"redeemed_count"`
	}
	if call(h, "GET", "/api/v1/me/activation", token, "", nil, 200, &member) != nil || !member.Active || member.ExpiresAt == nil || !member.ExpiresAt.Equal(expiry) || member.RedeemedCount != count {
		return errors.New("membership mismatch")
	}
	var history struct {
		Items []activation.Redemption `json:"items"`
	}
	if call(h, "GET", "/api/v1/me/activation-codes", token, "", nil, 200, &history) != nil || len(history.Items) != len(expected) {
		return errors.New("history mismatch")
	}
	for i, row := range history.Items {
		want := expected[i]
		// History returns activation.Redemption's Go field names, while the
		// redeem endpoint explicitly uses snake_case.
		if row.ID != want.ID || row.CodeID != want.CodeID || row.QueuePosition != want.QueuePosition || !row.EffectiveAt.Equal(want.EffectiveAt) || !row.ExpiresAt.Equal(want.ExpiresAt) {
			return errors.New("history row mismatch")
		}
	}
	return nil
}

// All requests use the in-process router. The inventory only exposes code
// prefixes: check the raw JSON as well as the decoded fields so a future
// plaintext field cannot silently pass through json.Unmarshal.
func verifyPages(h http.Handler, userToken, adminToken, userID string, bound, stock code, first, second redemption) error {
	if len(bound.Code) != 10 || len(stock.Code) != 10 || bound.Prefix != bound.Code[:2]+"********" || stock.Prefix != stock.Code[:2]+"********" {
		return errors.New("one-time code length or prefix mismatch")
	}
	userPath := "/api/v1/me/activation-codes"
	adminPath := "/api/v1/admin/activation-codes"
	detailPath := "/api/v1/admin/users/" + userID + "/activation-codes"
	// All three routes now support an explicit cursor mode while retaining the
	// offset contract. Mixing both modes or replaying a malformed cursor fails.
	for _, path := range []struct{ url, token string }{{userPath, userToken}, {adminPath, adminToken}, {detailPath, adminToken}} {
		for _, query := range []string{"cursor=opaque", "cursor=opaque&offset=0", "cursor=&offset=0", "cursor=&cursor="} {
			if call(h, "GET", path.url+"?"+query, path.token, "", nil, 422, nil) != nil {
				return errors.New("invalid activation cursor accepted")
			}
		}
	}
	for index, path := range []struct{ url, token string }{{userPath, userToken}, {adminPath, adminToken}, {detailPath, adminToken}} {
		var firstPage struct {
			Items      []json.RawMessage `json:"items"`
			NextCursor string            `json:"next_cursor"`
		}
		if e := call(h, "GET", path.url+"?limit=1&cursor=", path.token, "", nil, 200, &firstPage); e != nil || len(firstPage.Items) != 1 || firstPage.NextCursor == "" {
			if e != nil {
				return fmt.Errorf("first cursor page route=%d: %w", index, e)
			}
			return fmt.Errorf("first cursor page shape route=%d items=%d has_cursor=%t", index, len(firstPage.Items), firstPage.NextCursor != "")
		}
		var secondPage struct {
			Items      []json.RawMessage `json:"items"`
			NextCursor string            `json:"next_cursor"`
		}
		if call(h, "GET", path.url+"?limit=1&cursor="+neturl.QueryEscape(firstPage.NextCursor), path.token, "", nil, 200, &secondPage) != nil || len(secondPage.Items) != 1 || secondPage.NextCursor != "" || bytes.Equal(firstPage.Items[0], secondPage.Items[0]) {
			return errors.New("last cursor page mismatch")
		}
		for _, other := range []struct{ url, token string }{{userPath, userToken}, {adminPath, adminToken}, {detailPath, adminToken}} {
			if other.url == path.url {
				continue
			}
			if call(h, "GET", other.url+"?limit=1&cursor="+neturl.QueryEscape(firstPage.NextCursor), other.token, "", nil, 422, nil) != nil {
				return errors.New("cursor accepted by another identity domain")
			}
		}
	}
	for _, path := range []string{adminPath, detailPath} {
		if call(h, "GET", path+"?limit=1&offset=0", userToken, "", nil, 401, nil) != nil {
			return errors.New("user gained operator read access")
		}
	}
	if call(h, "GET", userPath+"?limit=1&offset=0", adminToken, "", nil, 401, nil) != nil {
		return errors.New("operator gained user read access")
	}
	for _, path := range []string{userPath, detailPath} {
		token := userToken
		if path == detailPath {
			token = adminToken
		}
		for offset, want := range []redemption{second, first} {
			var page struct {
				Items []activation.Redemption `json:"items"`
			}
			if call(h, "GET", fmt.Sprintf("%s?limit=1&offset=%d", path, offset), token, "", nil, 200, &page) != nil || len(page.Items) != 1 {
				return errors.New("history page mismatch")
			}
			row := page.Items[0]
			prefix := bound.Prefix
			if offset == 0 {
				prefix = stock.Prefix
			}
			if row.ID != want.ID || row.CodeID != want.CodeID || row.CodePrefix != prefix || row.UserID != userID || row.Duration != want.Duration || row.QueuePosition != want.QueuePosition || !row.EffectiveAt.Equal(want.EffectiveAt) || !row.ExpiresAt.Equal(want.ExpiresAt) {
				return errors.New("history order or ownership mismatch")
			}
		}
		var last struct {
			Items []activation.Redemption `json:"items"`
		}
		if call(h, "GET", path+"?limit=1&offset=2", token, "", nil, 200, &last) != nil || len(last.Items) != 0 {
			return errors.New("history last page not empty")
		}
	}
	for offset, want := range []code{stock, bound} {
		var page struct {
			Items []json.RawMessage `json:"items"`
		}
		if call(h, "GET", fmt.Sprintf("%s?limit=1&offset=%d", adminPath, offset), adminToken, "", nil, 200, &page) != nil || len(page.Items) != 1 {
			return errors.New("operator inventory page mismatch")
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(page.Items[0], &fields) != nil {
			return errors.New("operator inventory row malformed")
		}
		for key := range fields {
			if strings.EqualFold(key, "code") || strings.EqualFold(key, "plaintext") {
				return errors.New("operator inventory exposed plaintext field")
			}
		}
		var row activation.CodeRecord
		if json.Unmarshal(page.Items[0], &row) != nil || row.ID != want.ID || row.Prefix != want.Prefix || row.Duration != want.Duration || row.Status != "redeemed" || row.RedeemedUserID == nil || *row.RedeemedUserID != userID || row.RedeemedAt == nil || row.CreatedAt.IsZero() {
			return errors.New("operator inventory row mismatch")
		}
		if offset == 0 && row.IntendedUserID != nil || offset == 1 && (row.IntendedUserID == nil || *row.IntendedUserID != userID) {
			return errors.New("operator inventory binding mismatch")
		}
	}
	var last struct {
		Items []json.RawMessage `json:"items"`
	}
	if call(h, "GET", adminPath+"?limit=1&offset=2", adminToken, "", nil, 200, &last) != nil || len(last.Items) != 0 {
		return errors.New("operator inventory last page not empty")
	}
	return nil
}

func verifyStockExport(h http.Handler, adminToken, userToken string, stock code, unused bool) error {
	const path = "/api/v1/admin/activation-codes"
	var page struct {
		Items []activation.CodeRecord `json:"items"`
	}
	if err := call(h, "GET", path+"?cursor=", adminToken, "", nil, 200, &page); err != nil {
		return err
	}
	wantCode, wantStatus := "", "redeemed"
	if unused {
		wantCode, wantStatus = stock.Code, "unused"
	}
	var found bool
	for _, item := range page.Items {
		if item.ID == stock.ID {
			found = item.Code == wantCode && item.Status == wantStatus && item.Prefix == stock.Prefix
		}
	}
	if !found {
		return errors.New("activation inventory projection mismatch")
	}
	if err := call(h, "GET", path+"/export", userToken, "", nil, 401, nil); err != nil {
		return err
	}
	request := httptest.NewRequest("GET", path+"/export", nil)
	request.Header.Set("Authorization", "Bearer "+adminToken)
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != 200 || response.Header().Get("Content-Type") != activation.ExcelContentType || response.Header().Get("Cache-Control") != "no-store" {
		return errors.New("activation export response mismatch")
	}
	workbook, err := zip.NewReader(bytes.NewReader(response.Body.Bytes()), int64(response.Body.Len()))
	if err != nil {
		return err
	}
	sheet, err := workbook.Open("xl/worksheets/sheet1.xml")
	if err != nil {
		return err
	}
	defer sheet.Close()
	contents, err := io.ReadAll(sheet)
	if err != nil {
		return err
	}
	hasPlain := bytes.Contains(contents, []byte(">"+stock.Code+"</t>"))
	hasMask := bytes.Contains(contents, []byte(">"+stock.Prefix+"</t>"))
	if hasPlain != unused || (!unused && !hasMask) {
		return errors.New("workbook projection mismatch")
	}
	return nil
}

func verifyState(ctx context.Context, pool *pgxpool.Pool, userID, opID, boundKey, stockKey, boundCode, stockCode string, first, second redemption) error {
	var codes, redemptions, idem, version int
	var expiry time.Time
	var lastID string
	err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM public.activation_codes WHERE created_by=$2), (SELECT count(*) FROM public.activation_redemptions WHERE user_id=$1), (SELECT count(*) FROM public.idempotency_requests WHERE actor_type='operator' AND actor_id=$2 AND ((operation=$3 AND idempotency_key=$4) OR (operation=$5 AND idempotency_key=$6))), e.version,e.continuous_expires_at,e.last_redemption_id::text FROM public.user_activation_entitlements e WHERE e.user_id=$1`, userID, opID, boundOperation, boundKey, stockOperation, stockKey).Scan(&codes, &redemptions, &idem, &version, &expiry, &lastID)
	if err != nil {
		return err
	}
	if stockCode == "" {
		if codes != 1 || redemptions != 1 || idem != 1 || version != 0 || lastID != first.ID || !expiry.Equal(first.ExpiresAt) {
			return errors.New("unexpected first state")
		}
	} else if codes != 2 || redemptions != 2 || idem != 2 || version != 1 || lastID != second.ID || !expiry.Equal(second.ExpiresAt) {
		return errors.New("unexpected queued state")
	}
	var position int
	var effective, expires time.Time
	err = pool.QueryRow(ctx, `SELECT queue_position,effective_at,expires_at FROM public.activation_redemptions WHERE id=$1 AND user_id=$2 AND activation_code_id=$3`, first.ID, userID, boundCode).Scan(&position, &effective, &expires)
	if err != nil || position != 1 || !effective.Equal(first.EffectiveAt) || !expires.Equal(first.ExpiresAt) {
		return errors.New("first persisted row mismatch")
	}
	if stockCode != "" {
		err = pool.QueryRow(ctx, `SELECT queue_position,effective_at,expires_at FROM public.activation_redemptions WHERE id=$1 AND user_id=$2 AND activation_code_id=$3`, second.ID, userID, stockCode).Scan(&position, &effective, &expires)
		if err != nil || position != 2 || !effective.Equal(first.ExpiresAt) || !expires.Equal(second.ExpiresAt) {
			return errors.New("queued persisted row mismatch")
		}
	}
	return nil
}

func preflight(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var activationMigration bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.schema_migrations WHERE version=19)`).Scan(&activationMigration); err != nil || !activationMigration {
		return errors.New("schema mismatch")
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

func call(h http.Handler, method, path, token, key string, payload any, expected int, output any) error {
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
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	record := httptest.NewRecorder()
	h.ServeHTTP(record, req)
	if record.Code != expected {
		return fmt.Errorf("unexpected HTTP status %d expected %d", record.Code, expected)
	}
	if output != nil {
		return json.Unmarshal(record.Body.Bytes(), output)
	}
	return nil
}

// Resolve the two random accounts under a transaction. Any unknown dependent
// row causes a foreign-key failure or explicit cardinality check and rolls back.
func cleanup(ctx context.Context, pool *pgxpool.Pool, user, op identity, boundKey, stockKey string) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	resolve := func(table string, item *identity) error {
		var id, account string
		err := tx.QueryRow(ctx, `SELECT id::text,account FROM public.`+table+` WHERE account_normalized=lower($1) FOR UPDATE`, item.account).Scan(&id, &account)
		if errors.Is(err, pgx.ErrNoRows) {
			if item.id != "" {
				return errors.New("expected identity missing")
			}
			return nil
		}
		if err != nil || id == "" || account != item.account || item.id != "" && item.id != id {
			return errors.New("identity mismatch")
		}
		item.id = id
		return nil
	}
	if err = resolve("operators", &op); err != nil {
		return err
	}
	if err = resolve("users", &user); err != nil {
		return err
	}
	if op.id == "" {
		if user.id != "" {
			return errors.New("operator missing while user exists")
		}
		return tx.Commit(ctx)
	}
	scopedUser := user.id
	if scopedUser == "" {
		scopedUser = op.id
	} // A valid UUID for zero-row checks before registration.
	// Resolve code IDs from exact owned idempotency records, allowing cleanup
	// after a committed response is lost. Never discover codes by created_by
	// alone for deletion: an unrelated code must fail closed.
	var boundID, stockID string
	for _, item := range []struct {
		operation, key string
		id             *string
	}{{boundOperation, boundKey, &boundID}, {stockOperation, stockKey, &stockID}} {
		var status, resourceType string
		err = tx.QueryRow(ctx, `SELECT status,resource_type,resource_id::text FROM public.idempotency_requests WHERE actor_type='operator' AND actor_id=$1 AND operation=$2 AND idempotency_key=$3 FOR UPDATE`, op.id, item.operation, item.key).Scan(&status, &resourceType, item.id)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil || status != "succeeded" || resourceType != "activation_code" || *item.id == "" {
			return errors.New("idempotency ownership mismatch")
		}
	}
	var codeCount, idemCount, redemptionCount, entitlementCount int
	if err = tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM public.activation_codes WHERE created_by=$1), (SELECT count(*) FROM public.idempotency_requests WHERE actor_type='operator' AND actor_id=$1), (SELECT count(*) FROM public.activation_redemptions WHERE user_id=$2), (SELECT count(*) FROM public.user_activation_entitlements WHERE user_id=$2)`, op.id, scopedUser).Scan(&codeCount, &idemCount, &redemptionCount, &entitlementCount); err != nil {
		return err
	}
	expectedCodes := 0
	if boundID != "" {
		expectedCodes++
	}
	if stockID != "" {
		expectedCodes++
	}
	if codeCount != expectedCodes || idemCount != expectedCodes || redemptionCount > expectedCodes || entitlementCount > 1 || (user.id == "" && (boundID != "" || redemptionCount != 0 || entitlementCount != 0)) {
		return errors.New("unexpected dependent data")
	}
	for _, item := range []struct {
		id, duration, status string
		bound                bool
	}{{boundID, "1d", "redeemed", true}, {stockID, "7d", "", false}} {
		if item.id == "" {
			continue
		}
		var duration, status string
		var intended *string
		if err = tx.QueryRow(ctx, `SELECT duration_option,status,intended_user_id::text FROM public.activation_codes WHERE id=$1 AND created_by=$2 FOR UPDATE`, item.id, op.id).Scan(&duration, &status, &intended); err != nil || duration != item.duration || (item.bound && (intended == nil || *intended != user.id || status != "redeemed")) || (!item.bound && (intended != nil || status != "unused" && status != "redeemed")) {
			return errors.New("code ownership mismatch")
		}
	}
	// Both redemptions are traceable to the selected code IDs; no third code may
	// be swept up even if it happens to target the temporary account.
	var unknown bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.activation_redemptions WHERE user_id=$1 AND activation_code_id <> ALL($2::uuid[])) OR EXISTS(SELECT 1 FROM public.activation_codes WHERE intended_user_id=$1 AND id <> ALL($2::uuid[]))`, scopedUser, nonemptyIDs(boundID, stockID)).Scan(&unknown); err != nil || unknown {
		return errors.New("unexpected activation relation")
	}
	if user.id != "" {
		command, e := tx.Exec(ctx, `DELETE FROM public.user_activation_entitlements WHERE user_id=$1 AND last_redemption_id IN (SELECT id FROM public.activation_redemptions WHERE user_id=$1 AND activation_code_id=ANY($2::uuid[]))`, user.id, nonemptyIDs(boundID, stockID))
		if e != nil || command.RowsAffected() != int64(entitlementCount) {
			return errors.New("entitlement cleanup failed")
		}
		command, e = tx.Exec(ctx, `DELETE FROM public.activation_redemptions WHERE user_id=$1 AND activation_code_id=ANY($2::uuid[])`, user.id, nonemptyIDs(boundID, stockID))
		if e != nil || command.RowsAffected() != int64(redemptionCount) {
			return errors.New("redemption cleanup failed")
		}
	}
	for _, item := range []struct{ operation, key, id string }{{boundOperation, boundKey, boundID}, {stockOperation, stockKey, stockID}} {
		if item.id == "" {
			continue
		}
		command, e := tx.Exec(ctx, `DELETE FROM public.idempotency_requests WHERE actor_type='operator' AND actor_id=$1 AND operation=$2 AND idempotency_key=$3 AND resource_id=$4`, op.id, item.operation, item.key, item.id)
		if e != nil || command.RowsAffected() != 1 {
			return errors.New("idempotency cleanup failed")
		}
	}
	for _, id := range nonemptyIDs(boundID, stockID) {
		command, e := tx.Exec(ctx, `DELETE FROM public.activation_codes WHERE id=$1 AND created_by=$2 AND (intended_user_id IS NULL OR intended_user_id=$3)`, id, op.id, user.id)
		if e != nil || command.RowsAffected() != 1 {
			return errors.New("code cleanup failed")
		}
	}
	if err = deleteSessions(ctx, tx, "user_sessions", "user_id", user.id); err != nil {
		return err
	}
	if err = deleteSessions(ctx, tx, "operator_sessions", "operator_id", op.id); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM public.audit_events WHERE
		(actor_type='operator' AND actor_id=$1 AND action IN ('auth.login','activation.bound','activation.created','activation.exported')) OR
		(actor_type='user' AND actor_id=$2 AND action IN ('auth.registered','auth.login','activation.redeemed'))`, op.id, scopedUser); err != nil {
		return errors.New("operation audit cleanup failed")
	}
	if user.id != "" {
		command, e := tx.Exec(ctx, `DELETE FROM public.wallets WHERE user_id=$1 AND available_points=0 AND reserved_points=0 AND version=0`, user.id)
		if e != nil || command.RowsAffected() != 1 {
			return errors.New("wallet cleanup failed")
		}
		command, e = tx.Exec(ctx, `DELETE FROM public.users WHERE id=$1 AND account=$2 AND account_normalized=lower($2)`, user.id, user.account)
		if e != nil || command.RowsAffected() != 1 {
			return errors.New("user cleanup failed")
		}
	}
	command, e := tx.Exec(ctx, `DELETE FROM public.operators WHERE id=$1 AND account=$2 AND account_normalized=lower($2) AND created_by IS NULL`, op.id, op.account)
	if e != nil || command.RowsAffected() != 1 {
		return errors.New("operator cleanup failed")
	}
	return tx.Commit(ctx)
}

func nonemptyIDs(ids ...string) []string {
	var result []string
	for _, id := range ids {
		if id != "" {
			result = append(result, id)
		}
	}
	return result
}

func deleteSessions(ctx context.Context, tx pgx.Tx, table, foreignKey, ownerID string) error {
	if ownerID == "" {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT id::text FROM public.`+table+` WHERE `+foreignKey+`=$1`, ownerID)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(ids) > 1 {
		return errors.New("unexpected sessions")
	}
	for _, id := range ids {
		command, e := tx.Exec(ctx, `DELETE FROM public.`+table+` WHERE id=$1 AND `+foreignKey+`=$2`, id, ownerID)
		if e != nil || command.RowsAffected() != 1 {
			return errors.New("session cleanup failed")
		}
	}
	return nil
}
