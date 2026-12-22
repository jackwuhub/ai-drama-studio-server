package adminview

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type repoCall struct {
	sql  string
	args []any
}
type adminRepoMock struct {
	calls        []repoCall
	userValue    User
	userErr      error
	userRows     *adminRows
	rechargeRows *adminRows
	found        bool
	confirmErr   error
}

func (m *adminRepoMock) user(_ context.Context, id string) (User, error) {
	m.calls = append(m.calls, repoCall{userDetailQuery, []any{id}})
	return m.userValue, m.userErr
}
func (m *adminRepoMock) users(_ context.Context, search string, limit, offset int) (pgx.Rows, error) {
	m.calls = append(m.calls, repoCall{userProjection + ` WHERE ($1='' OR position(lower($1) in u.account_normalized)>0)
 ORDER BY u.created_at DESC,u.id DESC LIMIT $2 OFFSET $3`, []any{search, limit, offset}})
	return m.userRows, nil
}
func (m *adminRepoMock) recharges(_ context.Context, f RechargeFilter, limit, offset int) (pgx.Rows, error) {
	m.calls = append(m.calls, repoCall{`SELECT recharge rows`, []any{f.Username, f.From, f.To, nullAmount(f.AmountMin), nullAmount(f.AmountMax), limit, offset}})
	return m.rechargeRows, nil
}
func (m *adminRepoMock) confirmUser(_ context.Context, id, name string) pgx.Row {
	m.calls = append(m.calls, repoCall{`SELECT EXISTS(SELECT 1 FROM public.users
 WHERE id=$1 AND account_normalized=lower($2) AND status='active')`, []any{id, name}})
	return adminRow{values: []any{m.found}, err: m.confirmErr}
}

type adminRow struct {
	values []any
	err    error
}

func (r adminRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != len(r.values) {
		return fmt.Errorf("destinations mismatch")
	}
	for i, v := range r.values {
		p := reflect.ValueOf(dest[i])
		if !p.Elem().CanSet() {
			return fmt.Errorf("unsettable")
		}
		if v == nil {
			continue
		}
		if reflect.TypeOf(dest[i]).Elem().Kind() == reflect.Pointer {
			if p.Elem().Type().Elem() != reflect.TypeOf(v) {
				return fmt.Errorf("%T not assignable to %T", v, dest[i])
			}
			ptr := reflect.New(reflect.TypeOf(v))
			ptr.Elem().Set(reflect.ValueOf(v))
			p.Elem().Set(ptr)
			continue
		}
		x := reflect.ValueOf(v)
		if x.Type().AssignableTo(p.Elem().Type()) {
			p.Elem().Set(x)
		} else {
			return fmt.Errorf("%T not assignable to %T", v, dest[i])
		}
	}
	return nil
}

type adminRows struct {
	pgx.Rows
	data   [][]any
	i      int
	closed bool
	err    error
}

func (r *adminRows) Next() bool { return r.i < len(r.data) }
func (r *adminRows) Scan(dest ...any) error {
	v := r.data[r.i]
	r.i++
	return adminRow{values: v}.Scan(dest...)
}
func (r *adminRows) Err() error { return r.err }
func (r *adminRows) Close()     { r.closed = true }

func TestUserSearchIsLiteralAndBounded(t *testing.T) {
	for _, v := range []string{"", "a", "A_3", "aBc123"} {
		if !validSearch(v) {
			t.Errorf("rejected safe literal %q", v)
		}
	}
	for _, v := range []string{"%", "a%b", "a\\b", " a", "a-", "汉字", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} {
		if validSearch(v) {
			t.Errorf("accepted unsafe literal %q", v)
		}
	}
	if _, err := (*Service)(nil).Users(context.Background(), "%", "", 20); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unsafe search: %v", err)
	}
}
func TestPageAndRechargeFilters(t *testing.T) {
	for _, p := range []struct {
		cursor          string
		limit, expected int
	}{{"", 20, 0}, {"0", 1, 0}, {"100000", 100, 100000}} {
		got, err := validPage(p.cursor, p.limit)
		if err != nil || got != p.expected {
			t.Fatalf("page %#v = %d %v", p, got, err)
		}
	}
	for _, p := range []struct {
		cursor string
		limit  int
	}{{"-1", 20}, {"+1", 20}, {"100001", 20}, {"1x", 20}, {"1", 0}, {"1", 101}} {
		if _, err := validPage(p.cursor, p.limit); !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid page accepted: %#v", p)
		}
	}
	now := time.Now().UTC()
	before := now.Add(-time.Hour)
	for _, f := range []RechargeFilter{{Username: "bad%"}, {Source: "cash"}, {AmountMin: "-1"}, {AmountMax: "0.0000001"}, {AmountMin: "3", AmountMax: "2"}, {From: &now, To: &before}, {From: &now, To: &now}} {
		if err := validateRechargeFilter(f); !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid filter accepted: %#v", f)
		}
	}
	for _, f := range []RechargeFilter{{}, {Source: "manual", Username: "Alice", AmountMin: "0", AmountMax: "0.000001", From: &before, To: &now}, {Source: "self"}} {
		if err := validateRechargeFilter(f); err != nil {
			t.Errorf("valid filter rejected: %#v: %v", f, err)
		}
	}
}
func TestAccountConfirmationRejectsInvalidIDsAndNames(t *testing.T) {
	s := New(nil)
	for _, pair := range [][2]string{{"broken", "Alice"}, {"00000000-0000-0000-0000-000000000001", "Bad%"}, {"00000000-0000-0000-0000-00000000000z", "Alice"}} {
		if err := s.ConfirmUser(context.Background(), pair[0], pair[1]); !errors.Is(err, ErrInvalid) {
			t.Errorf("unsafe confirmation accepted: %#v: %v", pair, err)
		}
	}
}
func TestRepositoryProjectionsAndFilterArguments(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	from, to := now.Add(-time.Hour), now
	m := &adminRepoMock{userValue: User{EffectiveKeys: 12}, userRows: &adminRows{data: [][]any{{"id", "alice", "active", "5", "2", int(12), int(3), now}, {"id2", "bob", "active", "1", "0", int(1), int(0), now}}}, rechargeRows: &adminRows{data: [][]any{{"r", "u", "alice", "10", "1.25", "manual", "grant", nil, now, nil, nil, nil}, {"r2", "u", "alice", "11", "2.00", "manual", "reversed", nil, now, "4", "7", now}, {"r3", "u", "alice", "12", "3.00", "manual", "extra", nil, now, nil, nil, nil}}}}
	s := &Service{repo: m}
	u, err := s.User(ctx, "00000000-0000-0000-0000-000000000001")
	if err != nil || u.RemainingEffectiveKeys != 0 {
		t.Fatalf("user projection: %+v %v", u, err)
	}
	if strings.Contains(m.calls[0].sql, "password") || strings.Contains(m.calls[0].sql, "SELECT *") {
		t.Fatalf("unsafe user projection %s", m.calls[0].sql)
	}
	page, err := s.Users(ctx, "ali", "5", 1)
	if err != nil || page.NextCursor != "6" || !m.userRows.closed {
		t.Fatalf("users page/close: %+v %v closed=%v", page, err, m.userRows.closed)
	}
	if !reflect.DeepEqual(m.calls[1].args, []any{"ali", 2, 5}) {
		t.Fatalf("users args: %#v", m.calls[1].args)
	}
	f := RechargeFilter{Username: "Alice", From: &from, To: &to, AmountMin: "1.2", AmountMax: "3"}
	rp, err := s.Recharges(ctx, f, "7", 2)
	if err != nil || !m.rechargeRows.closed {
		t.Fatalf("recharge page/close: %+v %v", rp, err)
	}
	if rp.Items[0].ReferenceAmountIsPayment || rp.Items[0].Reversal != nil || rp.Items[1].Reversal == nil {
		t.Fatalf("payment/reversal projection: %#v", rp.Items)
	}
	want := []any{"Alice", &from, &to, nullAmount("1.2"), nullAmount("3"), 3, 7}
	if !reflect.DeepEqual(m.calls[2].args, want) {
		t.Fatalf("recharge filter arguments: %#v", m.calls[2].args)
	}
	if !strings.Contains(m.calls[0].sql, "SELECT u.id::text,u.account,u.status") || strings.Contains(m.calls[0].sql, "SELECT *") {
		t.Fatalf("privacy projection changed: %s", m.calls[0].sql)
	}
}

func TestNetRechargeTotalIsAnOperatorDetailField(t *testing.T) {
	now := time.Now().UTC()
	fields := []any{"id", "alice", "active", "5", "2", 1, 3, now}
	detail, err := scanUser(adminRow{values: append(fields, "123.456789")}, true)
	if err != nil || detail.TotalRechargedPoints != "123.456789" || detail.RemainingEffectiveKeys != 9 {
		t.Fatalf("user detail: %+v %v", detail, err)
	}
	list, err := scanUser(adminRow{values: fields}, false)
	if err != nil || list.TotalRechargedPoints != "" {
		t.Fatalf("user list: %+v %v", list, err)
	}
	if !strings.Contains(userDetailQuery, "'payment_recharge','payment_refund_capture'") ||
		!strings.Contains(userDetailQuery, "sum(v.recovered_points)") || strings.Contains(userProjection, "wallet_ledger") {
		t.Fatal("only the detail should aggregate recharge, reversal, and payment ledger amounts")
	}
}
func TestSelfRechargesAndConfirmRepository(t *testing.T) {
	m := &adminRepoMock{found: true}
	s := &Service{repo: m}
	p, err := s.Recharges(context.Background(), RechargeFilter{Source: "self"}, "", 5)
	if err != nil || len(p.Items) != 0 || len(m.calls) != 0 {
		t.Fatalf("self-source must be empty without query: %+v %v calls=%d", p, err, len(m.calls))
	}
	if err := s.ConfirmUser(context.Background(), "00000000-0000-0000-0000-000000000001", "Alice"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m.calls[0].args, []any{"00000000-0000-0000-0000-000000000001", "Alice"}) || !strings.Contains(m.calls[0].sql, "status='active'") {
		t.Fatalf("confirm SQL args: %+v", m.calls[0])
	}
}
