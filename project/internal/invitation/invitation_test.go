package invitation

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const testOwner = "11111111-1111-4111-8111-111111111111"

var testSecret = []byte(strings.Repeat("test-only-", 4))

func TestCodeFormatAndCursor(t *testing.T) {
	bytes := make([]byte, 24)
	code := "inv_" + base64.RawURLEncoding.EncodeToString(bytes)
	if !validLegacyCode(code) || validLegacyCode(code+"x") || validLegacyCode("activation_"+code) {
		t.Fatal("invite code accepted with incorrect format")
	}
	if !validUUID(testOwner) || validUUID("../11111111-1111-4111-8111-111111111111") {
		t.Fatal("UUID validation failed")
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	c, err := parseCursor(makeCursor(at, testOwner))
	if err != nil || !c.At.Equal(at) || c.ID != testOwner {
		t.Fatalf("cursor round trip: %+v %v", c, err)
	}
	if _, err = parseCursor("%broken"); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("malformed cursor: %v", err)
	}
	if pageLimit(0) != 20 || pageLimit(101) != 100 {
		t.Fatal("page limit bounds")
	}
}

func TestShortCodeGenerationAndLookup(t *testing.T) {
	s := NewService(nil, testSecret)
	for range 100 {
		code, err := generateShortCode()
		if canonical, ok := canonicalShortCode(code); err != nil || !ok || canonical != code {
			t.Fatal("generator did not produce six uppercase ASCII characters")
		}
	}
	for _, code := range []string{"", "ABCDE", "ABCDEFG", " ABCDE", "AB-C12", "AK123", "Ａ12345", "ACT_123"} {
		if _, ok := s.codeDigest(code); ok {
			t.Fatalf("accepted invalid format %q", code)
		}
	}
	short, ok := s.codeDigest("AB12XY")
	lower, lowerOK := s.codeDigest("ab12xY")
	wrong, _ := NewService(nil, []byte(strings.Repeat("z", 32))).codeDigest("AB12XY")
	if !ok || !lowerOK || short != lower || short == wrong || short == sha256.Sum256([]byte("AB12XY")) {
		t.Fatal("short-code digest is not canonical and keyed")
	}
	if _, ok := NewService(nil, nil).codeDigest("AB12XY"); ok {
		t.Fatal("short-code lookup must fail closed without a key")
	}
	legacy := "inv_" + strings.Repeat("Ab09-_", 5) + "XY"
	legacyHash, ok := s.codeDigest(legacy)
	legacyLower, lowerOK := s.codeDigest("inv_" + strings.ToLower(legacy[4:]))
	if !ok || !lowerOK || legacyHash != sha256.Sum256([]byte(legacy)) || legacyHash == legacyLower {
		t.Fatal("legacy digests must remain case-sensitive and use the original format")
	}
}

func TestScopedReferralCursors(t *testing.T) {
	at := time.Date(2026, 12, 15, 10, 11, 12, 123456000, time.UTC)
	otherOwner := "22222222-2222-4222-8222-222222222222"
	ownerScope := referralScope(testOwner)
	adminScope := adminReferralScope("Owner", nil, nil)
	direct := makeScopedCursor(at, testOwner, ownerScope)
	parsed, err := parseScopedCursor(direct, ownerScope)
	if err != nil || !parsed.At.Equal(at) || parsed.ID != testOwner {
		t.Fatalf("direct cursor round trip: %+v %v", parsed, err)
	}
	if _, err := parseScopedCursor(direct, referralScope(otherOwner)); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("cross-owner direct cursor accepted: %v", err)
	}
	if _, err := parseScopedCursor(direct, adminScope); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("direct cursor accepted by admin: %v", err)
	}
	admin := makeScopedCursor(at, testOwner, adminScope)
	if _, err := parseScopedCursor(admin, ownerScope); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("admin cursor accepted by direct: %v", err)
	}
	if _, err := parseScopedCursor(makeCursor(at, testOwner), ownerScope); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("legacy at/id cursor accepted by direct: %v", err)
	}
	if _, err := parseScopedCursor(makeCursor(at, testOwner), adminScope); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("legacy at/id cursor accepted by admin: %v", err)
	}
	if _, err := parseCursor(admin); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("v2 cursor accepted by code-list parser: %v", err)
	}
	first, err := parseScopedCursor("", ownerScope)
	if err != nil || first.ID != "ffffffff-ffff-ffff-ffff-ffffffffffff" {
		t.Fatalf("empty cursor should still start a page: %+v %v", first, err)
	}
}

func TestAdminCursorFilterBinding(t *testing.T) {
	at := time.Date(2026, 12, 15, 10, 11, 12, 123456000, time.UTC)
	from := at.Add(-time.Hour)
	to := at.Add(time.Hour)
	otherZone := time.FixedZone("other", 8*60*60)
	scope := adminReferralScope("OWNER", &from, &to)
	cursor := makeScopedCursor(at, testOwner, scope)
	if _, err := parseScopedCursor(cursor, adminReferralScope("owner", timePtr(from.In(otherZone)), timePtr(to.In(otherZone)))); err != nil {
		t.Fatalf("equivalent account/time filters must share scope: %v", err)
	}
	tests := []struct {
		name  string
		scope string
	}{
		{"account", adminReferralScope("different", &from, &to)},
		{"missing account", adminReferralScope("", &from, &to)},
		{"from", adminReferralScope("owner", timePtr(from.Add(time.Nanosecond)), &to)},
		{"to", adminReferralScope("owner", &from, timePtr(to.Add(time.Nanosecond)))},
		{"missing from", adminReferralScope("owner", nil, &to)},
		{"missing to", adminReferralScope("owner", &from, nil)},
		{"reversed bounds", adminReferralScope("owner", &to, &from)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := parseScopedCursor(cursor, tt.scope); !errors.Is(err, ErrInvalidCursor) {
				t.Fatalf("cross-filter cursor accepted: %v", err)
			}
		})
	}
	if _, err := (&Service{}).ListAdminReferrals(context.Background(), "owner", "", 10, &to, &from); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("reversed interval accepted: %v", err)
	}
}

func timePtr(t time.Time) *time.Time { return &t }

func TestScopedCursorRejectsNonCanonicalInput(t *testing.T) {
	at := time.Date(2026, 12, 15, 10, 11, 12, 0, time.UTC)
	scope := referralScope(testOwner)
	valid := makeScopedCursor(at, testOwner, scope)
	encode := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	data, err := base64.RawURLEncoding.DecodeString(valid)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err = json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	fields["extra"] = true
	extra, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	cases := []string{
		"%broken", valid + "=", strings.Repeat("a", 257),
		encode(fmt.Sprintf(`{"v":2,"at":%q,"id":%q,"scope":%q,"scope":%q}`, at.Format(time.RFC3339), testOwner, scope, scope)),
		encode(string(extra)),
		encode(fmt.Sprintf(`{"id":%q,"at":%q,"v":2,"scope":%q}`, testOwner, at.Format(time.RFC3339), scope)),
		encode(fmt.Sprintf(`{"v":1,"at":%q,"id":%q,"scope":%q}`, at.Format(time.RFC3339), testOwner, scope)),
		encode(fmt.Sprintf(`{"v":2,"at":%q,"id":%q,"scope":""}`, at.Format(time.RFC3339), testOwner)),
	}
	for _, text := range cases {
		if _, err := parseScopedCursor(text, scope); !errors.Is(err, ErrInvalidCursor) {
			t.Fatalf("noncanonical/invalid cursor accepted: %q, err %v", text, err)
		}
	}
}

func TestBindAbsentCodeDoesNotUseTransaction(t *testing.T) {
	s := NewService(nil, testSecret)
	if err := s.BindRegistration(context.Background(), nil, testOwner, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.BindRegistration(context.Background(), nil, testOwner, "bad"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestInvitationBindingLocksActiveCodeUntilCommit(t *testing.T) {
	if !strings.Contains(bindCodeSQL, "FOR SHARE") {
		t.Fatal("binding must serialize with code disabling")
	}
}

type repositoryRows struct {
	pgx.Rows
	values [][]any
	index  int
	closed bool
}

func (r *repositoryRows) Next() bool { return r.index < len(r.values) }
func (r *repositoryRows) Scan(dest ...any) error {
	values := r.values[r.index]
	r.index++
	if len(values) != len(dest) {
		return fmt.Errorf("scan column count: %d vs %d", len(values), len(dest))
	}
	for i, value := range values {
		if err := assignTestValue(dest[i], value); err != nil {
			return err
		}
	}
	return nil
}
func (r *repositoryRows) Err() error { return nil }
func (r *repositoryRows) Close()     { r.closed = true }

func assignTestValue(dest, value any) error {
	d := reflect.ValueOf(dest).Elem()
	if value == nil {
		d.SetZero()
		return nil
	}
	d.Set(reflect.ValueOf(value))
	return nil
}

type repositoryQuery struct {
	sql  string
	args []any
	rows *repositoryRows
}

func (q *repositoryQuery) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.sql, q.args = sql, args
	return q.rows, nil
}

func TestReadRepositorySQLAndSafeMapping(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 15, 1, 2, 3, 0, time.UTC)
	c := pageCursor{At: at, ID: testOwner}
	note := "safe note"
	t.Run("codes", func(t *testing.T) {
		q := &repositoryQuery{rows: &repositoryRows{values: [][]any{{testOwner, "inv_12345678", &note, "active", at, int64(7)}}}}
		items, err := (readRepository{q: q}).listCodes(ctx, testOwner, c, 21)
		if err != nil || len(items) != 1 || items[0].ID != testOwner || items[0].InvitedCount != 7 || items[0].Note == nil || *items[0].Note != note || !q.rows.closed {
			t.Fatalf("code scan: %+v %v", items, err)
		}
		if !strings.Contains(q.sql, "c.owner_user_id=$1") || strings.Contains(q.sql, "code_hash") || !reflect.DeepEqual(q.args, []any{testOwner, at, testOwner, 21}) {
			t.Fatalf("unsafe code query: %s %v", q.sql, q.args)
		}
	})
	t.Run("direct", func(t *testing.T) {
		q := &repositoryQuery{rows: &repositoryRows{values: [][]any{{testOwner, "user@example.com", at}}}}
		items, err := (readRepository{q: q}).listReferrals(ctx, testOwner, c, 21)
		if err != nil || len(items) != 1 || items[0].Account != "user@example.com" || !q.rows.closed {
			t.Fatalf("direct scan: %+v %v", items, err)
		}
		if !strings.Contains(q.sql, "r.inviter_user_id=$1") || !reflect.DeepEqual(q.args, []any{testOwner, at, testOwner, 21}) {
			t.Fatalf("unsafe direct query: %s %v", q.sql, q.args)
		}
	})
	t.Run("admin", func(t *testing.T) {
		from, to := at.Add(-time.Hour), at.Add(time.Hour)
		q := &repositoryQuery{rows: &repositoryRows{values: [][]any{{testOwner, "owner@example.com", "22222222-2222-4222-8222-222222222222", "child@example.com", at}}}}
		items, err := (readRepository{q: q}).listAdminReferrals(ctx, "OWNER@example.com", &from, &to, c, 21)
		if err != nil || len(items) != 1 || items[0].UpstreamAccount != "owner@example.com" || items[0].DownstreamAccount != "child@example.com" || !q.rows.closed {
			t.Fatalf("admin scan: %+v %v", items, err)
		}
		if !strings.Contains(q.sql, "p.account_normalized=lower($1)") || !strings.Contains(q.sql, "r.bound_at >= $2") || !strings.Contains(q.sql, "r.bound_at < $3") || !reflect.DeepEqual(q.args, []any{"OWNER@example.com", &from, &to, at, testOwner, 21}) {
			t.Fatalf("unsafe admin query: %s %v", q.sql, q.args)
		}
	})
}

type repositoryRow struct {
	values []any
	err    error
}

func (r repositoryRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	for i, value := range r.values {
		if err := assignTestValue(dest[i], value); err != nil {
			return err
		}
	}
	return nil
}

type repositoryWriter struct {
	queries   []string
	args      [][]any
	row       repositoryRow
	rowErrors []error
	execErr   error
}

type repositoryTx struct {
	pgx.Tx
	*repositoryWriter
}

func (tx repositoryTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return tx.repositoryWriter.QueryRow(ctx, sql, args...)
}
func (tx repositoryTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return tx.repositoryWriter.Exec(ctx, sql, args...)
}

func (w *repositoryWriter) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	w.queries, w.args = append(w.queries, sql), append(w.args, args)
	if len(w.rowErrors) > 0 {
		err := w.rowErrors[0]
		w.rowErrors = w.rowErrors[1:]
		return repositoryRow{err: err}
	}
	return w.row
}
func (w *repositoryWriter) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	w.queries, w.args = append(w.queries, sql), append(w.args, args)
	return pgconn.CommandTag{}, w.execErr
}

func TestWriteRepositoryLockOrderAndConstraint(t *testing.T) {
	ctx := context.Background()
	invitedID := "22222222-2222-4222-8222-222222222222"
	secret := "inv_" + base64.RawURLEncoding.EncodeToString(make([]byte, 24))
	s := NewService(nil, testSecret)
	w := &repositoryWriter{row: repositoryRow{values: []any{testOwner, "33333333-3333-4333-8333-333333333333"}}, execErr: &pgconn.PgError{Code: "23505", ConstraintName: "referral_bindings_pkey"}}
	hash := sha256.Sum256([]byte(secret))
	if err := s.BindRegistration(ctx, repositoryTx{repositoryWriter: w}, invitedID, secret); !errors.Is(err, ErrAlreadyBound) {
		t.Fatalf("unique binding error changed: %v", err)
	}
	if len(w.queries) != 2 || !strings.Contains(w.queries[0], "status='active' FOR SHARE") || !strings.Contains(w.queries[1], "INSERT INTO public.referral_bindings") || !reflect.DeepEqual(w.args[0], []any{hash[:]}) || !reflect.DeepEqual(w.args[1], []any{invitedID, w.row.values[1], w.row.values[0]}) {
		t.Fatalf("binding SQL/order: %v %v", w.queries, w.args)
	}
	created := time.Now().UTC()
	w = &repositoryWriter{row: repositoryRow{values: []any{created}}}
	note := "note"
	var got time.Time
	if err := (writeRepository{q: w}).insertCode(ctx, testOwner, invitedID, hash[:], secret[:12], &note, &got); err != nil || !got.Equal(created) || !strings.Contains(w.queries[0], "RETURNING created_at") || !reflect.DeepEqual(w.args[0], []any{testOwner, invitedID, hash[:], secret[:12], &note}) {
		t.Fatalf("code insert: %v %v %v", err, w.queries, w.args)
	}
}

func TestCreateRetriesOnlyDigestCollisionsAndNeverWritesPlaintext(t *testing.T) {
	s := NewService(nil, testSecret)
	createdAt := time.Now().UTC()
	collision := &pgconn.PgError{Code: "23505", ConstraintName: "invite_codes_code_hash_key"}
	other := &pgconn.PgError{Code: "23505", ConstraintName: "invite_codes_pkey"}
	for _, test := range []struct {
		name         string
		rowErrors    []error
		wantAttempts int
		wantSecret   string
	}{
		{"retry", []error{collision}, 2, "AB1232"},
		{"wrong constraint", []error{other}, 1, ""},
		{"retry budget", []error{collision, collision, collision, collision, collision, collision, collision, collision}, 8, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := &repositoryWriter{row: repositoryRow{values: []any{createdAt}}, rowErrors: test.rowErrors}
			attempts := 0
			generate := func() (string, error) { attempts++; return fmt.Sprintf("AB123%d", attempts), nil }
			item, err := createCode(context.Background(), writeRepository{q: w}, s.key, testOwner, "", generate)
			if (err != nil) != (test.wantSecret == "") || item.Secret != test.wantSecret || attempts != test.wantAttempts || len(w.args) != attempts {
				t.Fatal("incorrect creation result or retry behavior")
			}
			for i, args := range w.args {
				digest, _ := s.codeDigest(fmt.Sprintf("AB123%d", i+1))
				if !reflect.DeepEqual(args[2], digest[:]) || args[3] != shortCodeMask {
					t.Fatal("creation must write a keyed hash and constant mask")
				}
			}
		})
	}
}

// Set INVITATION_TEST_DATABASE_URL to a disposable database with migrations
// applied. The test uses a rollback for registrations and deletes its code.
func TestPostgresRegistrationAndQueries(t *testing.T) {
	url := os.Getenv("INVITATION_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("INVITATION_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err = pool.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if err = testdb.VerifyConnected(ctx, pool); err != nil {
		t.Fatal(err)
	}
	s := NewService(pool, testSecret)
	ownerID, err := randomUUID()
	if err != nil {
		t.Fatal(err)
	}
	invitedID, err := randomUUID()
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES($1,$2,$3,'test-only')`, ownerID, "itestowner_"+ownerID[:8], "itestowner_"+ownerID[:8])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = pool.Exec(ctx, `DELETE FROM public.users WHERE id=$1`, ownerID) }()
	created, err := s.CreateCode(ctx, ownerID, "integration")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = pool.Exec(ctx, `DELETE FROM public.invite_codes WHERE id=$1`, created.ID) }()
	if code, ok := canonicalShortCode(created.Secret); !ok || code != created.Secret || created.Prefix != shortCodeMask {
		t.Fatal("invalid one-time code")
	}
	hash, _ := s.codeDigest(created.Secret)
	var stored []byte
	if err = pool.QueryRow(ctx, `SELECT code_hash FROM public.invite_codes WHERE id=$1`, created.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(hash[:]) {
		t.Fatal("only digest must be stored")
	}
	page, err := s.ListCodes(ctx, ownerID, "", 20)
	if err != nil || len(page.Items) != 1 || page.Items[0].InvitedCount != 0 {
		t.Fatalf("owner-scoped codes %+v %v", page, err)
	}
	other, err := s.ListCodes(ctx, invitedID, "", 20)
	if err != nil || len(other.Items) != 0 {
		t.Fatalf("code leakage %+v %v", other, err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES($1,$2,$3,'test-only')`, invitedID, "itestinvite_"+invitedID[:8], "itestinvite_"+invitedID[:8])
	if err != nil {
		t.Fatal(err)
	}
	if err = s.BindRegistration(ctx, tx, invitedID, "inv_invalid"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("invalid code: %v", err)
	}
	if err = s.BindRegistration(ctx, tx, invitedID, strings.ToLower(created.Secret)); err != nil {
		t.Fatal(err)
	}
	if err = s.BindRegistration(ctx, tx, invitedID, created.Secret); !errors.Is(err, ErrAlreadyBound) {
		t.Fatalf("second binding: %v", err)
	}
	// PostgreSQL aborts the transaction on a constraint violation; roll back to
	// verify neither account nor referral can survive a failed registration.
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM public.users WHERE id=$1`, invitedID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rollback did not undo registration: %d %v", count, err)
	}
	second, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Rollback(ctx)
	_, err = second.Exec(ctx, `INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES($1,$2,$3,'test-only')`, invitedID, "itestinvite_"+invitedID[:8], "itestinvite_"+invitedID[:8])
	if err != nil {
		t.Fatal(err)
	}
	if err = s.BindRegistration(ctx, second, invitedID, created.Secret); err != nil {
		t.Fatal(err)
	}
	if err = second.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM public.referral_bindings WHERE invited_user_id=$1`, invitedID)
		_, _ = pool.Exec(ctx, `DELETE FROM public.users WHERE id=$1`, invitedID)
	}()
	refs, err := s.ListReferrals(ctx, ownerID, "", 20)
	if err != nil || len(refs.Items) != 1 || refs.Items[0].UserID != invitedID || refs.Items[0].Account != "itestinvite_"+invitedID[:8] {
		t.Fatalf("direct referrals %+v %v", refs, err)
	}
	admin, err := s.ListAdminReferrals(ctx, "ITESTOWNER_"+ownerID[:8], "", 20, nil, nil)
	if err != nil || len(admin.Items) != 1 || admin.Items[0].DownstreamUserID != invitedID {
		t.Fatalf("admin read-only referrals %+v %v", admin, err)
	}
	page, err = s.ListCodes(ctx, ownerID, "", 20)
	if err != nil || len(page.Items) != 1 || page.Items[0].InvitedCount != 1 {
		t.Fatalf("invitation use count %+v %v", page, err)
	}
	legacyTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer legacyTx.Rollback(ctx)
	legacyID, err := randomUUID()
	if err != nil {
		t.Fatal(err)
	}
	legacyInvitee, err := randomUUID()
	if err != nil {
		t.Fatal(err)
	}
	legacy := "inv_" + strings.ReplaceAll(legacyID, "-", "")
	legacyDigest := sha256.Sum256([]byte(legacy))
	var legacyCreatedAt time.Time
	if err = (writeRepository{q: legacyTx}).insertCode(ctx, legacyID, ownerID, legacyDigest[:], legacy[:12], nil, &legacyCreatedAt); err != nil {
		t.Fatal(err)
	}
	legacyAccount := "itestlegacy_" + legacyInvitee[:8]
	if _, err = legacyTx.Exec(ctx, `INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES($1,$2,$2,'test-only')`, legacyInvitee, legacyAccount); err != nil {
		t.Fatal(err)
	}
	if err = s.BindRegistration(ctx, legacyTx, legacyInvitee, legacy); err != nil {
		t.Fatalf("legacy code could not bind: %v", err)
	}
}
