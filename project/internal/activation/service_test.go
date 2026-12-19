package activation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestEndUTCAndCalendarEdges(t *testing.T) {
	cases := []struct {
		name, start string
		duration    Duration
		want        string
	}{
		{"day crossing leap", "2024-02-28T23:15:00Z", OneDay, "2024-02-29T23:15:00Z"},
		{"week crossing leap", "2024-02-27T10:30:00Z", SevenDays, "2024-03-05T10:30:00Z"},
		{"january leap month", "2024-01-31T12:34:56Z", OneMonth, "2024-02-29T12:34:56Z"},
		{"january common month", "2025-01-31T12:34:56Z", OneMonth, "2025-02-28T12:34:56Z"},
		{"end of march", "2025-03-31T00:00:00Z", OneMonth, "2025-04-30T00:00:00Z"},
		{"leap year", "2024-02-29T09:30:00Z", OneYear, "2025-02-28T09:30:00Z"},
		{"calendar year not 365 days", "2023-03-01T00:00:00Z", OneYear, "2024-03-01T00:00:00Z"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			start, _ := time.Parse(time.RFC3339, tt.start)
			want, _ := time.Parse(time.RFC3339, tt.want)
			got, err := End(start.In(time.FixedZone("offset", 8*3600)), tt.duration)
			if err != nil || !got.Equal(want) || got.Location() != time.UTC {
				t.Fatalf("End() = %v, %v; want %v UTC", got, err, want)
			}
		})
	}
	if _, err := End(time.Now(), "bad"); err != ErrInvalid {
		t.Fatalf("invalid option: %v", err)
	}
}

func TestQueuePeriodSerialAndExpired(t *testing.T) {
	now := time.Date(2024, 1, 31, 12, 0, 0, 0, time.UTC)
	firstStart, firstEnd, err := queuePeriod(now, nil, OneMonth)
	if err != nil || !firstStart.Equal(now) || !firstEnd.Equal(time.Date(2024, 2, 29, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("first: %v %v %v", firstStart, firstEnd, err)
	}
	secondStart, secondEnd, err := queuePeriod(now.Add(time.Hour), &firstEnd, OneMonth)
	if err != nil || !secondStart.Equal(firstEnd) || !secondEnd.Equal(time.Date(2024, 3, 29, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("queued: %v %v %v", secondStart, secondEnd, err)
	}
	thirdStart, _, err := queuePeriod(now.Add(90*24*time.Hour), &secondEnd, SevenDays)
	if err != nil || !thirdStart.Equal(now.Add(90*24*time.Hour)) {
		t.Fatalf("expired: %v %v", thirdStart, err)
	}
}

func TestIdempotencyKeyAndFingerprint(t *testing.T) {
	for _, key := range []string{"", " leading", "trailing ", "a\nb", string(make([]byte, 129))} {
		if validIdempotencyKey(key) {
			t.Fatalf("invalid key accepted: %q", key)
		}
	}
	if !validIdempotencyKey("ordinary-safe-key") || len(requestFingerprint("", OneDay)) != 64 ||
		requestFingerprint("", OneDay) == requestFingerprint("a", OneDay) ||
		requestFingerprint("a", OneDay) == requestFingerprint("a", SevenDays) {
		t.Fatal("key validation or parameter fingerprint failed")
	}
	var service *Service
	if _, err := service.CreateWithKey(context.Background(), "operator", OneDay, " "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid input: %v", err)
	}
	if _, _, err := service.CreateForUserWithKey(context.Background(), "operator", "user", OneDay, "\n"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid input: %v", err)
	}
}

func TestCursorScopeAndCanonicalShape(t *testing.T) {
	const user = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const other = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	const operator = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	for _, kind := range []string{historyCursorKind, operatorHistoryCursorKind, codesCursorKind} {
		principal, target := user, ""
		if kind == operatorHistoryCursorKind {
			principal, target = operator, user
		}
		if kind == codesCursorKind {
			principal = operator
		}
		c := pageCursor{Version: 1, Kind: kind, Scope: cursorScope(kind, principal, target), ID: user, Position: 12}
		if kind == codesCursorKind {
			c.Position = 0
			c.Time = "2025-01-02T03:04:05.123456Z"
		}
		token := encodeCursor(c)
		if len(token) > 256 {
			t.Fatalf("cursor too long: %d", len(token))
		}
		got, err := decodeCursor(token, kind, principal, target)
		if err != nil || got != c {
			t.Fatalf("roundtrip %s: %+v %v", kind, got, err)
		}
		for _, attempt := range []struct{ kind, principal, target string }{
			{historyCursorKind, principal, target}, {kind, other, target}, {kind, principal, other},
		} {
			if attempt.kind == kind && attempt.principal == principal && attempt.target == target {
				continue
			}
			if _, err := decodeCursor(token, attempt.kind, attempt.principal, attempt.target); !errors.Is(err, ErrInvalid) {
				t.Fatalf("cross scope accepted: %s -> %+v: %v", kind, attempt, err)
			}
		}
	}
	base := pageCursor{Version: 1, Kind: historyCursorKind, Scope: cursorScope(historyCursorKind, user, ""), Position: 1, ID: user}
	invalid := []string{"=", strings.Repeat("a", 257), encodeCursor(pageCursor{Version: 2, Kind: base.Kind, Scope: base.Scope, Position: 1, ID: user})}
	for _, bad := range []pageCursor{
		{Version: 1, Kind: base.Kind, Scope: base.Scope, Position: 0, ID: user},
		{Version: 1, Kind: base.Kind, Scope: base.Scope, Position: -1, ID: user},
		{Version: 1, Kind: base.Kind, Scope: base.Scope, Position: 1 << 31, ID: user},
		{Version: 1, Kind: base.Kind, Scope: base.Scope, Position: 1, ID: strings.ToUpper(user)},
		{Version: 1, Kind: base.Kind, Scope: base.Scope, Position: 1, ID: user, Time: "2025-01-01T00:00:00Z"},
	} {
		invalid = append(invalid, encodeCursor(bad))
	}
	for _, raw := range []string{`{"v":1,"k":"user_history","s":"` + base.Scope + `","p":1,"id":"` + user + `","extra":1}`, `{"id":"` + user + `","p":1,"s":"` + base.Scope + `","k":"user_history","v":1}`} {
		invalid = append(invalid, base64.RawURLEncoding.EncodeToString([]byte(raw)))
	}
	for _, token := range invalid {
		if _, err := decodeCursor(token, base.Kind, user, ""); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted malformed cursor %q: %v", token, err)
		}
	}
	for _, badTime := range []string{"2025-01-01T08:00:00+08:00", "2025-01-01T00:00:00.000Z", "not-a-time"} {
		c := pageCursor{Version: 1, Kind: codesCursorKind, Scope: cursorScope(codesCursorKind, operator, ""), Time: badTime, ID: user}
		if _, err := decodeCursor(encodeCursor(c), codesCursorKind, operator, ""); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted time %q", badTime)
		}
	}
	var nilService *Service
	if _, err := nilService.UserHistoryCursor(context.Background(), user, "", 10); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil pool: %v", err)
	}
	if _, err := nilService.OperatorUserHistoryCursor(context.Background(), operator, user, "", 10); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil pool: %v", err)
	}
	if _, err := nilService.OperatorCodesCursor(context.Background(), operator, "", 10); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil pool: %v", err)
	}
	if validCursorRequest(&Service{}, []string{user}, 0) || validCursorRequest(&Service{}, []string{user}, 101) {
		t.Fatal("invalid pagination limits accepted")
	}
	// Scope fingerprints are fixed-width, not exposed principal identifiers.
	if len(base.Scope) != 32 || strings.Contains(encodeCursor(base), user) {
		t.Fatal("cursor scope leaks direct identifier")
	}
	var decoded map[string]any
	data, _ := base64.RawURLEncoding.DecodeString(encodeCursor(base))
	if err := json.Unmarshal(data, &decoded); err != nil || decoded["s"] != base.Scope {
		t.Fatalf("cursor shape: %v", err)
	}
}

func TestCursorSQLOwnerAndOrdering(t *testing.T) {
	for _, fragment := range []string{"WHERE r.user_id=$1", "(r.queue_position,r.id)<($2::integer,$3::uuid)", "ORDER BY r.queue_position DESC, r.id DESC LIMIT $4"} {
		if !strings.Contains(cursorHistorySQL, fragment) {
			t.Fatalf("history SQL missing %q", fragment)
		}
	}
	for _, fragment := range []string{"(c.created_at,c.id)<($1::timestamptz,$2::uuid)", "ORDER BY c.created_at DESC, c.id DESC LIMIT $3"} {
		if !strings.Contains(cursorCodesSQL, fragment) {
			t.Fatalf("codes SQL missing %q", fragment)
		}
	}
	for _, forbidden := range []string{"code_hash", "plaintext", "created_by", "OFFSET"} {
		if strings.Contains(cursorHistorySQL, forbidden) || strings.Contains(cursorCodesSQL, forbidden) {
			t.Fatalf("unsafe projection or offset %q", forbidden)
		}
	}
}

type readQueryStub struct {
	sql  string
	args []any
	rows pgx.Rows
}

func (q *readQueryStub) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.sql, q.args = sql, args
	return q.rows, nil
}

type readRowsStub struct {
	pgx.Rows
	values [][]any
	index  int
	closed bool
}

func (r *readRowsStub) Next() bool { return r.index < len(r.values) }
func (r *readRowsStub) Scan(dest ...any) error {
	values := r.values[r.index]
	r.index++
	if len(values) != len(dest) {
		return fmt.Errorf("got %d columns, want %d", len(values), len(dest))
	}
	for i, value := range values {
		switch d := dest[i].(type) {
		case *string:
			*d = value.(string)
		case *int:
			*d = value.(int)
		case *int64:
			*d = value.(int64)
		case *bool:
			*d = value.(bool)
		case *time.Time:
			*d = value.(time.Time)
		case **string:
			*d = value.(*string)
		case **time.Time:
			*d = value.(*time.Time)
		case *[]byte:
			*d = value.([]byte)
		default:
			return fmt.Errorf("unexpected scan destination %T", d)
		}
	}
	return nil
}
func (r *readRowsStub) Close()     { r.closed = true }
func (r *readRowsStub) Err() error { return nil }

func TestReadRepositorySQLArgumentsAndProjection(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	user, code := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	redemption := []any{user, code, "ADS-12345678", "1d", user, 7, now, now, now}
	intended := user
	codeRow := []any{code, "ADS-12345678", "7d", "unused", &intended, (*string)(nil), (*time.Time)(nil), now, []byte(nil)}
	for _, tc := range []struct {
		name string
		sql  string
		args []any
		run  func(readRepository) error
		row  []any
	}{
		{"history offset", offsetHistorySQL, []any{user, 5, 2}, func(r readRepository) error {
			items, err := r.history(ctx, user, 5, 2)
			if err == nil && (len(items) != 1 || items[0].Duration != OneDay || items[0].QueuePosition != 7) {
				return fmt.Errorf("unexpected history projection: %+v", items)
			}
			return err
		}, redemption},
		{"history first page", cursorHistorySQL, []any{user, nil, nil, 6}, func(r readRepository) error {
			_, err := r.historyAfter(ctx, user, 0, "", 5)
			return err
		}, redemption},
		{"history continuation", cursorHistorySQL, []any{user, 7, code, 6}, func(r readRepository) error {
			_, err := r.historyAfter(ctx, user, 7, code, 5)
			return err
		}, redemption},
		{"codes offset", offsetCodesSQL, []any{5, 2}, func(r readRepository) error {
			items, err := r.operatorCodes(ctx, 5, 2)
			if err == nil && (len(items) != 1 || items[0].Duration != SevenDays || items[0].IntendedUserID == nil || *items[0].IntendedUserID != user) {
				return fmt.Errorf("unexpected code projection: %+v", items)
			}
			return err
		}, codeRow},
		{"codes first page", cursorCodesSQL, []any{nil, nil, 6}, func(r readRepository) error {
			_, err := r.codesAfter(ctx, time.Time{}, "", 5)
			return err
		}, codeRow},
		{"codes continuation", cursorCodesSQL, []any{now, code, 6}, func(r readRepository) error {
			_, err := r.codesAfter(ctx, now, code, 5)
			return err
		}, codeRow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := &readRowsStub{values: [][]any{tc.row}}
			q := &readQueryStub{rows: rows}
			if err := tc.run(readRepository{q: q}); err != nil {
				t.Fatal(err)
			}
			if q.sql != tc.sql || !sameReadArgs(q.args, tc.args) || !rows.closed {
				t.Fatalf("query=%q args=%v closed=%v", q.sql, q.args, rows.closed)
			}
		})
	}
	for _, fragment := range []string{"WHERE r.user_id=$1", "ORDER BY r.queue_position DESC LIMIT $2 OFFSET $3"} {
		if !strings.Contains(offsetHistorySQL, fragment) {
			t.Fatalf("offset history SQL missing %q", fragment)
		}
	}
	if strings.Contains(offsetCodesSQL, "created_by") || strings.Contains(cursorCodesSQL, "created_by") ||
		!strings.Contains(offsetCodesSQL, "ORDER BY c.created_at DESC, c.id DESC LIMIT $1 OFFSET $2") ||
		strings.Contains(offsetCodesSQL, "WHERE c.created_by") {
		t.Fatal("operator inventory must remain global and safely projected")
	}
}

func TestReadRepositoryMembershipAndOperatorStatus(t *testing.T) {
	ctx := context.Background()
	user, operator := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	expiry := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		name string
		sql  string
		args []any
		row  []any
		run  func(readRepository) error
	}{
		{name: "membership", sql: membershipSQL, args: []any{user}, row: []any{true, &expiry, true, int64(4)}, run: func(r readRepository) error {
			active, gotExpiry, entitled, count, err := r.membership(ctx, user)
			if err == nil && (!active || !entitled || count != 4 || gotExpiry == nil || !gotExpiry.Equal(expiry)) {
				return fmt.Errorf("unexpected membership projection: %v %v %v %v", active, gotExpiry, entitled, count)
			}
			return err
		}},
		{name: "active operator", sql: activeOperatorSQL, args: []any{operator}, row: []any{true}, run: func(r readRepository) error {
			active, err := r.activeOperator(ctx, operator)
			if err == nil && !active {
				return fmt.Errorf("operator unexpectedly inactive")
			}
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := &readRowsStub{values: [][]any{tc.row}}
			q := &readQueryStub{rows: rows}
			if err := tc.run(readRepository{q: q}); err != nil {
				t.Fatal(err)
			}
			if q.sql != tc.sql || !sameReadArgs(q.args, tc.args) || !rows.closed {
				t.Fatalf("query=%q args=%v closed=%v", q.sql, q.args, rows.closed)
			}
		})
	}
}

func TestHistoryCursorTrimsRepositoryLookahead(t *testing.T) {
	ctx := context.Background()
	user := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	first := "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	second := "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	rows := &readRowsStub{values: [][]any{
		{first, first, "ADS-12345678", "1d", user, 2, now, now, now},
		{second, second, "ADS-12345678", "7d", user, 1, now, now, now},
	}}
	q := &readQueryStub{rows: rows}
	page, err := historyCursor(ctx, readRepository{q: q}, user, pageCursor{}, historyCursorKind, user, "", 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != first || !rows.closed {
		t.Fatalf("page=%+v rows.closed=%v err=%v", page, rows.closed, err)
	}
	if got, err := decodeCursor(page.NextCursor, historyCursorKind, user, ""); err != nil || got.Position != 2 || got.ID != first {
		t.Fatalf("cursor=%+v err=%v", got, err)
	}
	if q.sql != cursorHistorySQL || !sameReadArgs(q.args, []any{user, nil, nil, 2}) {
		t.Fatalf("query=%q args=%v", q.sql, q.args)
	}
}

func sameReadArgs(got, want []any) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

type writeStep struct {
	fragment string
	args     []any
	values   []any
	tag      string
	err      error
}

type writeTxStub struct {
	pgx.Tx
	t       *testing.T
	steps   []writeStep
	current int
}

func (tx *writeTxStub) next(sql string, args []any) writeStep {
	tx.t.Helper()
	if tx.current >= len(tx.steps) {
		tx.t.Fatalf("unexpected SQL: %s", sql)
	}
	step := tx.steps[tx.current]
	tx.current++
	if !strings.Contains(sql, step.fragment) || step.args != nil && !sameWriteArgs(args, step.args) {
		tx.t.Fatalf("step %d SQL=%s args=%v; want fragment=%q args=%v", tx.current, sql, args, step.fragment, step.args)
	}
	return step
}

func sameWriteArgs(got, want []any) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		gotBytes, gotIsBytes := got[i].([]byte)
		wantBytes, wantIsBytes := want[i].([]byte)
		if gotIsBytes && wantIsBytes {
			if !bytes.Equal(gotBytes, wantBytes) {
				return false
			}
		} else if got[i] != want[i] {
			return false
		}
	}
	return true
}

func (tx *writeTxStub) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	step := tx.next(sql, args)
	if strings.Contains(sql, "INSERT INTO public.activation_redemptions") {
		if len(args) != 7 || args[1] != "code" || args[2] != "user" || args[3] != int64(1) {
			tx.t.Fatalf("unexpected redemption args: %v", args)
		}
		if _, ok := args[0].(string); !ok {
			tx.t.Fatalf("redemption ID is not a string: %v", args[0])
		}
	}
	return pgconn.NewCommandTag(step.tag), step.err
}

func (tx *writeTxStub) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	step := tx.next(sql, args)
	return writeRowStub{step: step}
}

type writeRowStub struct{ step writeStep }

func (row writeRowStub) Scan(dest ...any) error {
	if row.step.err != nil {
		return row.step.err
	}
	if len(dest) != len(row.step.values) {
		return fmt.Errorf("scan columns %d != %d", len(dest), len(row.step.values))
	}
	for i, v := range row.step.values {
		switch p := dest[i].(type) {
		case *string:
			*p = v.(string)
		case *bool:
			*p = v.(bool)
		case *time.Time:
			*p = v.(time.Time)
		case *int64:
			*p = v.(int64)
		case **string:
			*p = v.(*string)
		case **time.Time:
			*p = v.(*time.Time)
		default:
			return fmt.Errorf("unexpected destination %T", p)
		}
	}
	return nil
}

func (tx *writeTxStub) done() {
	tx.t.Helper()
	if tx.current != len(tx.steps) {
		tx.t.Fatalf("executed %d SQL steps, expected %d", tx.current, len(tx.steps))
	}
}

func TestWriteRepositoryCreationOrderAndErrors(t *testing.T) {
	ctx := context.Background()
	tx := &writeTxStub{t: t, steps: []writeStep{
		{fragment: "FROM public.operators WHERE id = $1", args: []any{"op"}, values: []any{true}},
		{fragment: "ON CONFLICT (actor_type,actor_id,operation,idempotency_key) DO NOTHING", tag: "INSERT 0 1"},
		{fragment: "idempotency_key=$3 FOR UPDATE", args: []any{"op", createOperation, "key"}, values: []any{"different-id", "fingerprint", "processing"}},
	}}
	if err := requireOperator(ctx, tx, "op"); err != nil {
		t.Fatal(err)
	}
	// A collision must be rejected without reaching user/code locks or inserts.
	if err := registerCreation(ctx, tx, "op", createOperation, "key", "fingerprint"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("colliding idempotency row: %v", err)
	}
	tx.done()
	for _, tc := range []struct {
		name   string
		values []any
		err    error
		want   error
	}{
		{"absent", nil, pgx.ErrNoRows, ErrInactive},
		{"inactive", []any{false}, nil, ErrInactive},
		{"db error", nil, errors.New("database failed"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &writeTxStub{t: t, steps: []writeStep{{fragment: "FROM public.users WHERE id = $1 FOR UPDATE", args: []any{"user"}, values: tc.values, err: tc.err}}}
			err := lockUser(ctx, stub, "user")
			if tc.want != nil && !errors.Is(err, tc.want) || tc.want == nil && err != tc.err {
				t.Fatalf("lockUser error: %v", err)
			}
			stub.done()
		})
	}
	finish := &writeTxStub{t: t, steps: []writeStep{{fragment: "AND status='processing'", args: []any{"op", createOperation, "key", "code"}, tag: "UPDATE 0"}}}
	if err := finishCreation(ctx, finish, "op", createOperation, "key", "code"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("zero updated rows: %v", err)
	}
	finish.done()
}

func TestWriteRepositoryCodeInsertBinding(t *testing.T) {
	ctx := context.Background()
	var hash [32]byte
	hash[0] = 42
	for _, tc := range []struct {
		name     string
		user     string
		intended any
	}{
		{"inventory", "", nil},
		{"bound", "user", "user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := &writeTxStub{t: t, steps: []writeStep{{fragment: "ON CONFLICT (code_hash) DO NOTHING", args: []any{"code", hash[:], "AA****", "7d", "operator", tc.intended, []byte(nil)}, tag: "INSERT 0 1"}}}
			if ok, err := (writeRepository{tx: tx}).insertCode(ctx, "code", hash, "AA****", SevenDays, "operator", tc.user, nil); err != nil || !ok {
				t.Fatalf("insert: %v %v", ok, err)
			}
			tx.done()
		})
	}
}

func TestWriteRepositoryRedemptionSQLOrder(t *testing.T) {
	ctx := context.Background()
	plain, _ := secretForTest(t)
	hash := sha256.Sum256([]byte(plain))
	now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	end := now.AddDate(0, 0, 1)
	tx := &writeTxStub{t: t, steps: []writeStep{
		{fragment: "WHERE code_hash = $1 FOR UPDATE", args: []any{hash[:]}, values: []any{"code", plain[:12], "1d", "unused", (*string)(nil)}},
		{fragment: "SELECT clock_timestamp()", values: []any{now}},
		{fragment: "ORDER BY queue_position DESC LIMIT 1", args: []any{"user"}, err: pgx.ErrNoRows},
		{fragment: "INSERT INTO public.activation_redemptions", tag: "INSERT 0 1"},
		{fragment: "WHERE id = $1 AND status = 'unused'", args: []any{"code"}, tag: "UPDATE 1"},
		{fragment: "INSERT INTO public.user_activation_entitlements", tag: "INSERT 0 1"},
	}}
	record, err := (&Service{}).redeemLocked(ctx, tx, "user", plain)
	if err != nil || record.CodeID != "code" || record.QueuePosition != 1 || !record.EffectiveAt.Equal(now) || !record.ExpiresAt.Equal(end) {
		t.Fatalf("redemption %+v, error %v", record, err)
	}
	tx.done()
}

func TestWriteRepositoryRedemptionRejectsBeforeClockAndOnUpdate(t *testing.T) {
	ctx := context.Background()
	plain, _ := secretForTest(t)
	hash := sha256.Sum256([]byte(plain))
	for _, tc := range []struct {
		name     string
		status   string
		intended *string
	}{
		{"already redeemed", "redeemed", nil},
		{"other intended user", "unused", func() *string { s := "other"; return &s }()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := &writeTxStub{t: t, steps: []writeStep{{fragment: "WHERE code_hash = $1 FOR UPDATE", args: []any{hash[:]}, values: []any{"code", plain[:12], "1d", tc.status, tc.intended}}}}
			if _, err := (&Service{}).redeemLocked(ctx, tx, "user", plain); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("unavailable code: %v", err)
			}
			tx.done()
		})
	}
	now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	tx := &writeTxStub{t: t, steps: []writeStep{
		{fragment: "WHERE code_hash = $1 FOR UPDATE", args: []any{hash[:]}, values: []any{"code", plain[:12], "1d", "unused", (*string)(nil)}},
		{fragment: "SELECT clock_timestamp()", values: []any{now}},
		{fragment: "ORDER BY queue_position DESC LIMIT 1", args: []any{"user"}, err: pgx.ErrNoRows},
		{fragment: "INSERT INTO public.activation_redemptions", tag: "INSERT 0 1"},
		{fragment: "WHERE id = $1 AND status = 'unused'", args: []any{"code"}, tag: "UPDATE 0"},
	}}
	if _, err := (&Service{}).redeemLocked(ctx, tx, "user", plain); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("zero code updates: %v", err)
	}
	tx.done()
}

func secretForTest(t *testing.T) (string, [32]byte) {
	t.Helper()
	plain := "ADS-" + strings.Repeat("a1", 32)
	return plain, sha256.Sum256([]byte(plain))
}

// ACTIVATION_TEST_DATABASE_URL must reference a disposable migrated PostgreSQL
// database. The test creates and removes only its own operator and user rows.
func TestPostgresCreationIdempotency(t *testing.T) {
	url := os.Getenv("ACTIVATION_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("ACTIVATION_TEST_DATABASE_URL not configured")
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
	if err := pool.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if err := testdb.VerifyConnected(ctx, pool); err != nil {
		t.Fatal(err)
	}
	op, _ := newID()
	user, _ := newID()
	if _, err := pool.Exec(ctx, `INSERT INTO public.operators(id,account,account_normalized,password_hash)
		VALUES($1,$2,$2,'test-only')`, op, "activation_op_"+op[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO public.users(id,account,account_normalized,password_hash)
		VALUES($1,$2,$2,'test-only')`, user, "activation_u_"+user[:8]); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM public.user_activation_entitlements WHERE user_id=$1`, user)
		_, _ = pool.Exec(ctx, `DELETE FROM public.activation_redemptions WHERE user_id=$1`, user)
		_, _ = pool.Exec(ctx, `DELETE FROM public.idempotency_requests WHERE actor_type='operator' AND actor_id=$1`, op)
		_, _ = pool.Exec(ctx, `DELETE FROM public.activation_codes WHERE created_by=$1`, op)
		_, _ = pool.Exec(ctx, `DELETE FROM public.users WHERE id=$1`, user)
		_, _ = pool.Exec(ctx, `DELETE FROM public.operators WHERE id=$1`, op)
	}()
	s, err := NewWithSecret(pool, base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	// Contending requests must have one successful caller and one unreplayable
	// committed result, with exactly one code/redemption and one queue entry.
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			code, redemption, err := s.CreateForUserWithKey(ctx, op, user, OneDay, "same-user-key")
			if err == nil && (code.Plaintext == "" || redemption.CodeID != code.ID) {
				err = errors.New("successful creation lacks matching one-time code")
			}
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	var successes, committed int
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrAlreadyCommitted):
			committed++
		default:
			t.Fatalf("concurrent creation: %v", err)
		}
	}
	if successes != 1 || committed != 1 {
		t.Fatalf("success=%d committed=%d", successes, committed)
	}
	if _, _, err := s.CreateForUserWithKey(ctx, op, user, SevenDays, "same-user-key"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("same key different duration: %v", err)
	}
	otherUser, _ := newID()
	if _, _, err := s.CreateForUserWithKey(ctx, op, otherUser, OneDay, "same-user-key"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("same key different user: %v", err)
	}
	code, err := s.CreateWithKey(ctx, op, SevenDays, "inventory-key")
	if err != nil || code.Plaintext == "" {
		t.Fatalf("inventory first creation: %v", err)
	}
	if repeated, err := s.CreateWithKey(ctx, op, SevenDays, "inventory-key"); !errors.Is(err, ErrAlreadyCommitted) || repeated.Plaintext != "" {
		t.Fatalf("inventory replay: %+v %v", repeated, err)
	}
	if _, err := s.CreateWithKey(ctx, op, OneDay, "inventory-key"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("inventory changed parameters: %v", err)
	}
	var codes, redemptions, rows, leaked int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.activation_codes WHERE created_by=$1`, op).Scan(&codes); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.activation_redemptions WHERE user_id=$1`, user).Scan(&redemptions); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE response_body::text LIKE '%' || $2 || '%')
		FROM public.idempotency_requests WHERE actor_id=$1`, op, code.Plaintext).Scan(&rows, &leaked); err != nil {
		t.Fatal(err)
	}
	if codes != 2 || redemptions != 1 || rows != 2 || leaked != 0 {
		t.Fatalf("codes=%d redemptions=%d idempotency rows=%d plaintext leaks=%d", codes, redemptions, rows, leaked)
	}
	page, err := s.OperatorCodesCursor(ctx, op, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, record := range page.Items {
		if record.ID == code.ID {
			found = record.Code == code.Plaintext && record.Prefix == code.Prefix
		}
	}
	if !found {
		t.Fatal("unused stock code not recoverable by authorized operator")
	}
	if _, err := s.Redeem(ctx, user, strings.ToLower(code.Plaintext)); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.activation_codes WHERE created_by=$1 AND code_ciphertext IS NOT NULL`, op).Scan(&remaining); err != nil || remaining != 1 {
		t.Fatalf("ciphertext retention: remaining=%d error=%v", remaining, err)
	}
}
