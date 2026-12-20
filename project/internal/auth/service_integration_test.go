package auth

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// AUTH_TEST_DATABASE_URL must designate a disposable PostgreSQL database.
// This suite creates its own temporary schema and never modifies public tables.
func integrationService(t *testing.T) *Service {
	t.Helper()
	uri := os.Getenv("AUTH_TEST_DATABASE_URL")
	if uri == "" {
		t.Skip("AUTH_TEST_DATABASE_URL not set")
	}
	if err := testdb.Validate(uri); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	admin, err := pgxpool.New(ctx, uri)
	if err != nil {
		t.Fatal(err)
	}
	if err := testdb.VerifyConnected(ctx, admin); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	schema := "test_auth_" + strings.ReplaceAll(strings.ReplaceAll(t.Name(), "/", "_"), "-", "_")
	if _, err = admin.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := admin.Exec(cleanupCtx, `DROP SCHEMA `+schema+` CASCADE`); err != nil {
			t.Errorf("cleanup disposable schema: %v", err)
		}
		admin.Close()
	})
	config, err := pgxpool.ParseConfig(uri)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	_, err = pool.Exec(ctx, `
CREATE TABLE users(id uuid PRIMARY KEY,account text NOT NULL,account_normalized text UNIQUE NOT NULL,password_hash text NOT NULL,status text NOT NULL DEFAULT 'active',password_changed_at timestamptz DEFAULT now(),created_at timestamptz NOT NULL DEFAULT now(),updated_at timestamptz DEFAULT now());
CREATE TABLE operators(id uuid PRIMARY KEY,account text NOT NULL,account_normalized text UNIQUE NOT NULL,password_hash text NOT NULL,status text NOT NULL DEFAULT 'active',created_by uuid REFERENCES operators(id),password_changed_at timestamptz DEFAULT now(),created_at timestamptz NOT NULL DEFAULT now(),updated_at timestamptz DEFAULT now());
CREATE TABLE wallets(user_id uuid PRIMARY KEY REFERENCES users(id));
CREATE TABLE invite_codes(id uuid PRIMARY KEY,owner_user_id uuid NOT NULL REFERENCES users(id),code_hash bytea UNIQUE NOT NULL,code_prefix text NOT NULL,status text NOT NULL DEFAULT 'active');
CREATE TABLE referral_bindings(invited_user_id uuid PRIMARY KEY REFERENCES users(id),inviter_user_id uuid REFERENCES users(id),invite_code_id uuid REFERENCES invite_codes(id),bound_at timestamptz DEFAULT now());
CREATE TABLE user_sessions(id uuid PRIMARY KEY,user_id uuid NOT NULL REFERENCES users(id),refresh_token_hash bytea UNIQUE NOT NULL,token_family_id uuid NOT NULL,credential_version bigint DEFAULT 0,expires_at timestamptz NOT NULL,revoked_at timestamptz,last_used_at timestamptz,created_at timestamptz DEFAULT now());
CREATE TABLE operator_sessions(id uuid PRIMARY KEY,operator_id uuid NOT NULL REFERENCES operators(id),refresh_token_hash bytea UNIQUE NOT NULL,token_family_id uuid NOT NULL,credential_version bigint DEFAULT 0,expires_at timestamptz NOT NULL,revoked_at timestamptz,last_used_at timestamptz,created_at timestamptz DEFAULT now());
CREATE TABLE audit_events(id uuid PRIMARY KEY,actor_type text NOT NULL,actor_id uuid,action text NOT NULL,resource_type text NOT NULL,resource_id uuid,outcome text NOT NULL,occurred_at timestamptz NOT NULL DEFAULT clock_timestamp());`, pgx.QueryExecModeSimpleProtocol)
	if err != nil {
		t.Fatal(err)
	}
	// Invitation deliberately uses public schema-qualified tables. The integration
	// test tests rollback with an invalid code, before any public lookup occurs.
	s, err := New(pool, strings.Repeat("S", 32))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRegistrationRollbackAndSessionLifecycle(t *testing.T) {
	s := integrationService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	password := "integration test"
	if _, err := s.Register(ctx, "Alice", password, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("short account registration: %v", err)
	}
	if _, err := s.Register(ctx, "alice1", password, "invalid-invite"); !errors.Is(err, ErrInvalidInvite) {
		t.Fatalf("invalid invite: %v", err)
	}
	var count int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("registration not rolled back: %d %v", count, err)
	}
	i, err := s.Register(ctx, "Alice1", password, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Register(ctx, "ALICE1", password, ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("case-insensitive uniqueness: %v", err)
	}
	var wallets int
	s.db.QueryRow(ctx, `SELECT count(*) FROM wallets WHERE user_id=$1`, i.ID).Scan(&wallets)
	if wallets != 1 {
		t.Fatal("wallet not created atomically")
	}
	tokens, err := s.Login(ctx, User, "alice1", password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Authenticate(ctx, Operator, tokens.AccessToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("user token entered operator domain: %v", err)
	}
	if _, err = s.Authenticate(ctx, User, tokens.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("refresh token accepted as access token: %v", err)
	}
	p, err := s.Authenticate(ctx, User, tokens.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if me, err := s.Me(ctx, p); err != nil || me.ID != i.ID || me.Account != "Alice1" {
		t.Fatalf("user Me: %+v %v", me, err)
	}
	rotated, err := s.Refresh(ctx, User, tokens.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Authenticate(ctx, User, tokens.AccessToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("rotated access token remains valid: %v", err)
	}
	if _, err = s.Refresh(ctx, User, tokens.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("replay accepted: %v", err)
	}
	if _, err = s.Authenticate(ctx, User, rotated.AccessToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("replayed family remains valid: %v", err)
	}
	tokens, err = s.Login(ctx, User, "alice1", password)
	if err != nil {
		t.Fatal(err)
	}
	p, err = s.Authenticate(ctx, User, tokens.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ChangePassword(ctx, p, password, "new passphrase"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Authenticate(ctx, User, tokens.AccessToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("old access token valid after password change: %v", err)
	}
	if _, err = s.Refresh(ctx, User, tokens.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("old refresh token valid after password change: %v", err)
	}
	if _, err = s.Login(ctx, User, "alice1", password); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("old password valid: %v", err)
	}
	if _, err = s.Login(ctx, User, "alice1", "new passphrase"); err != nil {
		t.Fatal(err)
	}
	_ = p
}

func TestNativeLoginRefreshAfterAccessExpiryAndLogout(t *testing.T) {
	s := integrationService(t)
	ctx := t.Context()
	const password = "native pass 123"
	user, err := s.Register(ctx, "Alice1", password, "")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a short account created before the new registration rules.
	if _, err := s.db.Exec(ctx, `UPDATE users SET account='Ab_1', account_normalized='ab_1' WHERE id=$1`, user.ID); err != nil {
		t.Fatal(err)
	}
	initial, err := s.Login(ctx, User, "ab_1", password)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Authenticate(ctx, User, initial.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	var noDeadline bool
	if err := s.db.QueryRow(ctx, `SELECT expires_at='infinity'::timestamptz FROM user_sessions WHERE id=$1`, p.SessionID).Scan(&noDeadline); err != nil || !noDeadline {
		t.Fatalf("native deadline persisted: %v", err)
	}
	expired := s.sign(User, user.ID, p.SessionID, time.Now().Add(-time.Hour))
	if _, err := s.Authenticate(ctx, User, expired); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("short-lived access token accepted after expiry: %v", err)
	}
	if _, err := s.RefreshWeb(ctx, User, initial.RefreshToken, ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("browser accepted native refresh: %v", err)
	}
	next, err := s.Refresh(ctx, User, initial.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	p, err = s.Authenticate(ctx, User, next.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Logout(ctx, p, next.RefreshToken); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Refresh(ctx, User, next.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked native refresh accepted: %v", err)
	}
}

func TestBrowserSessionRollingExpiryAndRevocation(t *testing.T) {
	s := integrationService(t)
	ctx := context.Background()
	const password = "browser pass 123"
	user, err := s.Register(ctx, "Alice12345678901", password, "")
	if err != nil {
		t.Fatal(err)
	}
	initial, err := s.LoginWeb(ctx, User, user.Account, password)
	if err != nil {
		t.Fatal(err)
	}
	// Shorten the first cookie's server-side lifetime to exercise renewal.
	if _, err := s.db.Exec(ctx, `UPDATE user_sessions SET expires_at=clock_timestamp()+interval '1 day' WHERE token_family_id=$1`, initial.BrowserSession); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Refresh(ctx, User, initial.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("native refresh accepted browser token: %v", err)
	}
	if _, err = s.RefreshWeb(ctx, User, initial.RefreshToken, "previous-family"); !errors.Is(err, ErrSessionChanged) {
		t.Fatalf("tab attached to a different family can renew cookie: %v", err)
	}
	rotated, err := s.RefreshWeb(ctx, User, initial.RefreshToken, initial.BrowserSession)
	if err != nil {
		t.Fatal(err)
	}
	if rotated.RefreshToken == initial.RefreshToken || rotated.BrowserSession != initial.BrowserSession {
		t.Fatal("browser token did not rotate in the original family")
	}
	var expiry time.Time
	if err = s.db.QueryRow(ctx, `SELECT expires_at FROM user_sessions WHERE token_family_id=$1 AND revoked_at IS NULL`, initial.BrowserSession).Scan(&expiry); err != nil || time.Until(expiry) < RefreshIdleWindow-time.Minute {
		t.Fatalf("expiry did not roll: %v %v", expiry, err)
	}
	if _, err = s.Authenticate(ctx, User, initial.AccessToken); err != nil {
		t.Fatalf("other browser tab lost access after rotation: %v", err)
	}
	if _, err = s.RefreshWeb(ctx, User, initial.RefreshToken, ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("replayed token accepted: %v", err)
	}
	if _, err = s.Authenticate(ctx, User, rotated.AccessToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("family not revoked after reuse: %v", err)
	}
	loggedIn, err := s.LoginWeb(ctx, User, user.Account, password)
	if err != nil {
		t.Fatal(err)
	}
	principal, err := s.LogoutWeb(ctx, User, loggedIn.RefreshToken, loggedIn.BrowserSession)
	if err != nil || principal.ID != user.ID {
		t.Fatalf("cookie-only browser logout: %+v %v", principal, err)
	}
	if _, err = s.Authenticate(ctx, User, loggedIn.AccessToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("access valid after cookie-only logout: %v", err)
	}
}

func TestBootstrapOnlyOnceAndOperatorIsolation(t *testing.T) {
	s := integrationService(t)
	ctx := context.Background()
	password := "operator pass123"
	root, err := s.BootstrapOperator(ctx, "Admin1", password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.BootstrapOperator(ctx, "Other1", password); !errors.Is(err, ErrConflict) {
		t.Fatalf("second bootstrap: %v", err)
	}
	if _, err := s.db.Exec(ctx, `UPDATE operators SET account='Admin', account_normalized='admin' WHERE id=$1`, root.ID); err != nil {
		t.Fatal(err)
	}
	tokens, err := s.LoginWeb(ctx, Operator, "admin", password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Authenticate(ctx, User, tokens.AccessToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("operator entered user domain: %v", err)
	}
	p, err := s.Authenticate(ctx, Operator, tokens.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != root.ID {
		t.Fatal("wrong operator ID")
	}
	if me, err := s.Me(ctx, p); err != nil || me.ID != root.ID {
		t.Fatalf("operator Me: %+v %v", me, err)
	}
	if _, err = s.CreateOperator(ctx, p, "Staff1", "staff password"); err != nil {
		t.Fatal(err)
	}
	if items, err := s.Operators(ctx); err != nil || len(items) != 2 {
		t.Fatalf("operators listing: %+v %v", items, err)
	}
	if err = s.Rename(ctx, p, "Short"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("short rename: %v", err)
	}
	if err = s.Rename(ctx, p, "NewAdmin12345678"); err != nil {
		t.Fatal(err)
	}
	if err = s.ChangePassword(ctx, p, password, "new operator123"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Authenticate(ctx, Operator, tokens.AccessToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("operator password change did not revoke sessions: %v", err)
	}
}

func TestDisableOperatorRevokesSessionsAndPreservesActorHistory(t *testing.T) {
	s := integrationService(t)
	ctx := context.Background()
	const password = "operator pass123"
	admin, err := s.BootstrapOperator(ctx, "Admin1", password)
	if err != nil {
		t.Fatal(err)
	}
	actor := Principal{Domain: Operator, ID: admin.ID}
	staff, err := s.CreateOperator(ctx, actor, "Staff1", password)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := s.Login(ctx, Operator, staff.Account, password)
	if err != nil {
		t.Fatal(err)
	}
	staffActor := Principal{Domain: Operator, ID: staff.ID}
	if err := s.RecordOperation(ctx, staffActor, "auth.login", "operator", staff.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DisableOperator(ctx, actor, admin.ID); !errors.Is(err, ErrSelfDisable) {
		t.Fatalf("self-disable: %v", err)
	}
	for range 2 {
		if err := s.DisableOperator(ctx, actor, staff.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Login(ctx, Operator, staff.Account, password); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("disabled operator can log in: %v", err)
	}
	if _, err := s.Refresh(ctx, Operator, tokens.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("disabled operator can refresh: %v", err)
	}
	if _, err := s.Authenticate(ctx, Operator, tokens.AccessToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("disabled operator can authenticate: %v", err)
	}
	var liveSessions int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM operator_sessions WHERE operator_id=$1 AND revoked_at IS NULL`, staff.ID).Scan(&liveSessions); err != nil || liveSessions != 0 {
		t.Fatalf("operator sessions not revoked: %d %v", liveSessions, err)
	}
	page, err := s.OperatorOperations(ctx, actor, "", 1, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].Action != "operator.disabled" || page.NextCursor == "" {
		t.Fatalf("first operation page: %+v %v", page, err)
	}
	page, err = s.OperatorOperations(ctx, actor, page.NextCursor, 1, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].ActorAccount != staff.Account || page.NextCursor != "" {
		t.Fatalf("disabled operator audit history: %+v %v", page, err)
	}
	userActor := Principal{Domain: User, ID: staff.ID}
	if _, err = s.db.Exec(ctx, `INSERT INTO users(id, account, account_normalized, password_hash) VALUES($1,'Viewer','viewer','test-hash')`, userActor.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordOperation(ctx, userActor, "auth.login", "user", ""); err != nil {
		t.Fatal(err)
	}
	var events int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE actor_type='user' AND actor_id=$1 AND action='auth.login'`, userActor.ID).Scan(&events); err != nil || events != 1 {
		t.Fatalf("user audit event not preserved: %d %v", events, err)
	}
}

func TestOperatorOperationsIsolateActorsBeforePaginationAndAccountFiltering(t *testing.T) {
	s := integrationService(t)
	ctx := context.Background()
	const staffID = "10000000-0000-4000-8000-000000000000"
	const adminID = "20000000-0000-4000-8000-000000000000"
	const viewerID = "30000000-0000-4000-8000-000000000000"
	_, err := s.db.Exec(ctx, `
INSERT INTO operators(id,account,account_normalized,password_hash,status) VALUES
($1,'Support','support','test-hash','disabled'), ($2,'Admin','admin','test-hash','active');
INSERT INTO users(id,account,account_normalized,password_hash) VALUES
($1,'SUPPORT','support','test-hash'), ($3,'Viewer','viewer','test-hash');
INSERT INTO audit_events(id,actor_type,actor_id,action,resource_type,outcome,occurred_at) VALUES
(gen_random_uuid(),'operator',$1,'staff.event','operator','succeeded','2025-01-01T00:00:00Z'),
(gen_random_uuid(),'user',$1,'user.event','user','succeeded','2025-01-01T00:00:01Z'),
(gen_random_uuid(),'operator',$2,'admin.event','user','succeeded','2025-01-01T00:00:02Z'),
(gen_random_uuid(),'user',$3,'viewer.event','user','succeeded','2025-01-01T00:00:03Z'),
(gen_random_uuid(),'system',NULL,'system.event','user','succeeded','2025-01-01T00:00:04Z');`, pgx.QueryExecModeSimpleProtocol, staffID, adminID, viewerID)
	if err != nil {
		t.Fatal(err)
	}
	admin := Principal{Domain: Operator, ID: adminID}
	page, err := s.OperatorOperations(ctx, admin, "", 1, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].Action != "admin.event" || page.Items[0].ActorType != Operator || page.Items[0].ResourceType != "user" || page.NextCursor == "" {
		t.Fatalf("first operator page: %+v, %v", page, err)
	}
	page, err = s.OperatorOperations(ctx, admin, page.NextCursor, 1, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].Action != "staff.event" || page.Items[0].ActorType != Operator || page.NextCursor != "" {
		t.Fatalf("second operator page: %+v, %v", page, err)
	}
	page, err = s.OperatorOperations(ctx, admin, "", 1, "  sUpPoRt  ")
	if err != nil || len(page.Items) != 1 || page.Items[0].Action != "staff.event" || page.Items[0].ActorAccount != "Support" || page.Items[0].ActorType != Operator || page.NextCursor != "" {
		t.Fatalf("shared account/ID matched outside operator domain: %+v, %v", page, err)
	}
	page, err = s.OperatorOperations(ctx, admin, "", 20, "Viewer")
	if err != nil || len(page.Items) != 0 || page.NextCursor != "" {
		t.Fatalf("user-only account matched an operator query: %+v, %v", page, err)
	}
}
