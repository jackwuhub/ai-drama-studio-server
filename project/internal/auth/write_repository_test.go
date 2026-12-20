package auth

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type writeCall struct {
	sql  string
	args []any
}
type authWriteMock struct {
	calls []writeCall
	rows  []pgx.Row
}

func (m *authWriteMock) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	m.calls = append(m.calls, writeCall{sql, args})
	if len(m.rows) == 0 {
		return authReadErrorRow{errors.New("unexpected query")}
	}
	r := m.rows[0]
	m.rows = m.rows[1:]
	return r
}
func (m *authWriteMock) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	m.calls = append(m.calls, writeCall{sql, args})
	return pgconn.NewCommandTag("UPDATE 1"), nil
}
func assertWriteSQL(t *testing.T, m *authWriteMock, expected ...string) {
	t.Helper()
	var actual []string
	for _, c := range m.calls {
		actual = append(actual, c.sql)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("SQL order: got %q, want %q", actual, expected)
	}
	for _, sql := range actual {
		if strings.Contains(sql, "%s") {
			t.Fatalf("dynamic SQL template: %q", sql)
		}
	}
}

func TestWriteRepositoryRefreshAndReplayOrdering(t *testing.T) {
	ctx := context.Background()
	expiry := pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}
	created := time.Now().Add(-time.Hour)
	for _, tc := range []struct {
		domain                              Domain
		lock, old, rotate, identity, family string
	}{
		{User, userRefreshLockSQL, userOldRevokeSQL, userRotateSQL, userRefreshIdentitySQL, userFamilyRevokeSQL},
		{Operator, operatorRefreshLockSQL, operatorOldRevokeSQL, operatorRotateSQL, operatorRefreshIdentitySQL, operatorFamilyRevokeSQL},
	} {
		m := &authWriteMock{rows: []pgx.Row{
			authReadRow{[]any{"sid", "id", "family", (*time.Time)(nil), expiry, "active"}},
			authReadRow{[]any{"Alice", "active", created}},
		}}
		r := writeRepository{q: m}
		s, err := r.refreshLock(ctx, tc.domain, []byte("old"))
		if err != nil || s.sid != "sid" || s.revoked != nil {
			t.Fatalf("lock: %+v %v", s, err)
		}
		if err = r.revokeOld(ctx, tc.domain, s.sid); err != nil {
			t.Fatal(err)
		}
		if err = r.rotate(ctx, tc.domain, "next", s.id, []byte("new"), s.family, s.expiry); err != nil {
			t.Fatal(err)
		}
		i, err := r.refreshIdentity(ctx, tc.domain, s.id)
		if err != nil || i.ID != "id" || i.Account != "Alice" {
			t.Fatalf("identity: %+v %v", i, err)
		}
		assertWriteSQL(t, m, tc.lock, tc.old, tc.rotate, tc.identity)
		if !reflect.DeepEqual(m.calls[2].args, []any{"next", "id", []byte("new"), "family", expiry}) {
			t.Fatalf("rotate args: %v", m.calls[2].args)
		}

		revoked := time.Now()
		m = &authWriteMock{rows: []pgx.Row{authReadRow{[]any{"sid", "id", "family", &revoked, expiry, "active"}}}}
		r = writeRepository{q: m}
		s, err = r.refreshLock(ctx, tc.domain, []byte("old"))
		if err != nil || s.revoked == nil {
			t.Fatalf("replay lock: %+v %v", s, err)
		}
		if err := r.revokeFamily(ctx, tc.domain, s.family); err != nil {
			t.Fatal(err)
		}
		assertWriteSQL(t, m, tc.lock, tc.family)
		if !reflect.DeepEqual(m.calls[1].args, []any{"family"}) {
			t.Fatalf("family args: %v", m.calls[1].args)
		}
	}
}

func TestNativeUserRefreshHasNoDeadline(t *testing.T) {
	m := &authWriteMock{}
	r := writeRepository{q: m}
	if err := r.issue(t.Context(), User, "sid", "id", []byte("digest"), "family", false); err != nil {
		t.Fatal(err)
	}
	assertWriteSQL(t, m, nativeUserIssueSQL)
	if !strings.Contains(m.calls[0].sql, "'infinity'::timestamptz") {
		t.Fatal("native login must not set a deadline")
	}
	now := time.Now()
	legacy := pgtype.Timestamptz{Time: now.Add(time.Hour), Valid: true}
	if !refreshWindowOpen(User, false, legacy, now) || refreshWindowOpen(User, false, legacy, now.Add(24*time.Hour)) {
		t.Fatal("legacy expiry must not be bypassed")
	}
	persistent := nextRefreshExpiry(User, false, legacy, now)
	later := now.AddDate(20, 0, 0)
	if !refreshWindowOpen(User, false, persistent, later) || refreshWindowOpen(User, true, persistent, later) || refreshWindowOpen(Operator, false, persistent, later) {
		t.Fatal("unlimited refresh escaped native user scope or expired")
	}
	if browser := nextRefreshExpiry(User, true, legacy, now); !browser.Time.Equal(now.Add(RefreshIdleWindow)) || browser.InfinityModifier != pgtype.Finite {
		t.Fatal("browser refresh window changed")
	}
	if nextRefreshExpiry(Operator, false, legacy, now) != legacy {
		t.Fatal("operator refresh window changed")
	}
}

func TestWriteRepositoryPasswordAndDomainWhitelist(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		domain                              Domain
		lock, update, revoke, issue, logout string
	}{
		{User, userPasswordLockSQL, userPasswordUpdateSQL, userPasswordRevokeSQL, userIssueSQL, userLogoutSQL},
		{Operator, operatorPasswordLockSQL, operatorPasswordUpdateSQL, operatorPasswordRevokeSQL, operatorIssueSQL, operatorLogoutSQL},
	} {
		m := &authWriteMock{rows: []pgx.Row{authReadRow{[]any{"old-hash"}}}}
		r := writeRepository{q: m}
		old, err := r.passwordLock(ctx, tc.domain, "id")
		if err != nil || old != "old-hash" {
			t.Fatalf("lock: %q %v", old, err)
		}
		if err = r.passwordUpdate(ctx, tc.domain, "id", "new-hash"); err != nil {
			t.Fatal(err)
		}
		if err = r.passwordRevoke(ctx, tc.domain, "id"); err != nil {
			t.Fatal(err)
		}
		if err = r.issue(ctx, tc.domain, "sid", "id", []byte("digest"), "family", true); err != nil {
			t.Fatal(err)
		}
		if _, err = r.logout(ctx, tc.domain, "sid", []byte("digest")); err != nil {
			t.Fatal(err)
		}
		assertWriteSQL(t, m, tc.lock, tc.update, tc.revoke, tc.issue, tc.logout)
	}
	m := &authWriteMock{}
	r := writeRepository{q: m}
	bad := Domain("users; DROP TABLE operators")
	if err := r.issue(ctx, bad, "", "", nil, "", false); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if _, err := r.refreshLock(ctx, bad, nil); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if err := r.revokeFamily(ctx, bad, ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if err := r.revokeOld(ctx, bad, ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if err := r.rotate(ctx, bad, "", "", nil, "", pgtype.Timestamptz{}); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if _, err := r.refreshIdentity(ctx, bad, ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if _, err := r.logout(ctx, bad, "", nil); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if _, err := r.passwordLock(ctx, bad, ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if err := r.passwordUpdate(ctx, bad, "", ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if err := r.passwordRevoke(ctx, bad, ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if len(m.calls) != 0 {
		t.Fatalf("unknown domain executed SQL: %+v", m.calls)
	}
	s := &Service{}
	if _, err := s.Refresh(ctx, bad, "usr_r_"+strings.Repeat("a", 43)); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if err := s.Logout(ctx, Principal{Domain: bad}, "usr_r_token"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if err := s.ChangePassword(ctx, Principal{Domain: bad}, "old", "valid password"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
}

func TestWriteRepositoryIdentityAndBootstrapFixedSQL(t *testing.T) {
	ctx := context.Background()
	created := time.Unix(1720000000, 0)
	m := &authWriteMock{rows: []pgx.Row{
		authReadRow{[]any{"active", created}},
		authReadRow{[]any{"active", created}},
		authReadRow{[]any{false}},
		authReadRow{[]any{"active", created}},
	}}
	r := writeRepository{q: m}
	registered, err := r.register(ctx, "user-id", "Alice", "hash")
	if err != nil || registered.ID != "user-id" || registered.Status != "active" {
		t.Fatalf("register: %+v %v", registered, err)
	}
	if err := r.wallet(ctx, "user-id"); err != nil {
		t.Fatal(err)
	}
	if err := r.rename(ctx, "operator-id", "Renamed"); err != nil {
		t.Fatal(err)
	}
	createdOperator, err := r.createOperator(ctx, "operator-id", "Staff", "hash", "creator-id")
	if err != nil || createdOperator.Account != "Staff" || createdOperator.Status != "active" {
		t.Fatalf("create: %+v %v", createdOperator, err)
	}
	if err := r.bootstrapLock(ctx); err != nil {
		t.Fatal(err)
	}
	exists, err := r.bootstrapExists(ctx)
	if err != nil || exists {
		t.Fatalf("exists: %v %v", exists, err)
	}
	bootstrap, err := r.bootstrapOperator(ctx, "root-id", "Admin", "hash")
	if err != nil || bootstrap.Account != "Admin" || bootstrap.Status != "active" {
		t.Fatalf("bootstrap: %+v %v", bootstrap, err)
	}
	assertWriteSQL(t, m, registerUserSQL, walletInsertSQL, renameOperatorSQL, createOperatorSQL, bootstrapLockSQL, bootstrapExistsSQL, bootstrapOperatorSQL)
	if !reflect.DeepEqual(m.calls[0].args, []any{"user-id", "Alice", "hash"}) || !reflect.DeepEqual(m.calls[3].args, []any{"operator-id", "Staff", "hash", "creator-id"}) {
		t.Fatalf("identity insert args: %+v", m.calls)
	}
}
