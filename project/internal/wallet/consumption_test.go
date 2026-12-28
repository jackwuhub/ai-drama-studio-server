package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestConsumptionHistoryRejectsUntrustedInputs(t *testing.T) {
	const validUser = "00000000-0000-0000-0000-000000000001"
	now := time.Now()
	for _, tc := range []struct {
		user, cursor string
		filter       ConsumptionFilter
		limit        int
	}{
		{"", "", ConsumptionFilter{}, 20},
		{validUser, "", ConsumptionFilter{Category: "other"}, 20},
		{validUser, "not-a-uuid", ConsumptionFilter{}, 20},
		{validUser, "", ConsumptionFilter{}, 101},
		{validUser, "", ConsumptionFilter{APIKeyID: "not-a-uuid"}, 20},
		{validUser, "", ConsumptionFilter{OfferingID: "model-public-name"}, 20},
		{validUser, "", ConsumptionFilter{From: &now, To: &now}, 20},
	} {
		if _, err := consumptionHistory(t.Context(), &struct{ consumptionDB }{}, tc.user, tc.filter, tc.cursor, tc.limit); !errors.Is(err, ErrInput) {
			t.Fatalf("invalid input accepted: %+v: %v", tc, err)
		}
	}
}

func TestConsumptionHistoryServiceFacadeUsesRepositoryTransaction(t *testing.T) {
	if got, ok := reflect.TypeOf(Service{}).FieldByName("pool"); !ok || got.PkgPath == "" {
		t.Fatal("wallet pool implementation must remain package-private")
	}
	if _, ok := reflect.TypeOf(Service{}).FieldByName("Pool"); ok {
		t.Fatal("wallet Service must not export its storage pool")
	}
}

func TestWalletServiceConsumptionFacadeFailsClosedWithoutPool(t *testing.T) {
	if (&Service{}).Available() {
		t.Fatal("unconfigured service advertised as available")
	}
	if _, err := (Service{}).ConsumptionHistory(context.Background(), "00000000-0000-0000-0000-000000000001", ConsumptionFilter{}, "", 20); !errors.Is(err, ErrInput) {
		t.Fatalf("unconfigured wallet service error = %v", err)
	}
}

type readCall struct {
	sql  string
	args []any
}

type readMock struct {
	row   readRow
	rows  *readRows
	calls []readCall
}

func (m *readMock) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	m.calls = append(m.calls, readCall{sql, args})
	return m.row
}

func (m *readMock) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	m.calls = append(m.calls, readCall{sql, args})
	return m.rows, nil
}

type readRow struct {
	values []any
	err    error
}

func (r readRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return assignReadValues(dest, r.values)
}

func assignReadValues(dest, values []any) error {
	if len(dest) != len(values) {
		return fmt.Errorf("scan destination count %d != values %d", len(dest), len(values))
	}
	for i, v := range values {
		d := reflect.ValueOf(dest[i])
		if d.Kind() != reflect.Pointer || !reflect.TypeOf(v).AssignableTo(d.Elem().Type()) {
			return fmt.Errorf("read scan type at %d: %T to %T", i, v, dest[i])
		}
		d.Elem().Set(reflect.ValueOf(v))
	}
	return nil
}

type readRows struct {
	pgx.Rows
	values [][]any
	index  int
	closed bool
	err    error
}

func (r *readRows) Next() bool { return r.index < len(r.values) }
func (r *readRows) Scan(dest ...any) error {
	values := r.values[r.index]
	r.index++
	return assignReadValues(dest, values)
}
func (r *readRows) Err() error { return r.err }
func (r *readRows) Close()     { r.closed = true }

func TestReadRepositoryOwnerAndSafeFields(t *testing.T) {
	const user = "00000000-0000-4000-8000-000000000001"
	const cursor = "00000000-0000-4000-8000-000000000002"
	const key = "00000000-0000-4000-8000-000000000004"
	const offering = "00000000-0000-4000-8000-000000000005"
	now := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	from, to := now.Add(-time.Hour), now.Add(time.Hour)
	filter := ConsumptionFilter{Category: "image", APIKeyID: key, OfferingID: offering, From: &from, To: &to}
	scopeArgs := []any{user, "image", &from, &to, key, offering}
	m := &readMock{row: readRow{values: []any{now}}}
	repo := readRepository{q: m}
	at, err := repo.cursorCreatedAt(t.Context(), user, filter, cursor)
	if err != nil || !at.Equal(now) {
		t.Fatalf("cursor owner lookup: %v, %v", at, err)
	}
	if !strings.Contains(m.calls[0].sql, "WHERE "+consumptionJobScope+" AND j.id=$7") || !reflect.DeepEqual(m.calls[0].args, append(scopeArgs, cursor)) {
		t.Fatalf("cursor must be owner- and filter-bound: %+v", m.calls[0])
	}
	m.row = readRow{err: pgx.ErrNoRows}
	if _, err := repo.cursorCreatedAt(t.Context(), user, filter, cursor); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("foreign cursor must not reveal owner: %v", err)
	}
	charge, due := "0.000000", "1.000001"
	const pendingJob = "00000000-0000-4000-8000-000000000003"
	m.rows = &readRows{values: [][]any{
		{cursor, offering, "image_edit", "succeeded", now, charge, "0.000000", &charge, "0.000000", &charge, "request", "0.500000", "openai", "delivered", "settled", "test key", []byte(`{"stream":false}`), []byte(nil), (*float64)(nil), []byte(nil), []byte(nil), []byte(nil), "", &charge, []byte(nil)},
		{pendingJob, offering, "image_edit", "settlement_pending", now, "0.000000", "0.000000", (*string)(nil), "0.500000", &due, "request", "0.500000", "https://invalid.example/icon.jpg", "delivered", "pending", "", []byte(nil), []byte(nil), (*float64)(nil), []byte(nil), []byte(nil), []byte(nil), "", (*string)(nil), []byte(nil)},
	}}
	items, err := repo.jobs(t.Context(), user, filter, &now, cursor, 21)
	if err != nil || len(items) != 2 || !m.rows.closed {
		t.Fatalf("jobs scan/close: %+v, %v", items, err)
	}
	if items[0].Icon != "openai" || items[1].Icon != "" {
		t.Fatal("unsafe or missing public icon")
	}
	if items[0].KeyAlias != "test key" || items[0].Stream == nil || *items[0].Stream || items[1].Stream != nil {
		t.Fatal("recorded and missing request modes must remain distinct")
	}
	if settled := items[0]; settled.JobID != cursor || settled.ActualChargedPoints == nil || *settled.ActualChargedPoints != charge || settled.PrepaidPoints != "0.500000" || settled.BillingUnit != "request" {
		t.Fatalf("settled zero charge: %+v", settled)
	}
	if pending := items[1]; pending.JobID != pendingJob || pending.ActualChargedPoints != nil || pending.ReservedPoints != "0.500000" || pending.DuePoints == nil || *pending.DuePoints != due || pending.DeliveryStatus != "delivered" || pending.SettlementStatus != "pending" {
		t.Fatalf("pending settlement and hold: %+v", pending)
	}
	jobCall := m.calls[len(m.calls)-1]
	if !reflect.DeepEqual(jobCall.args, append(scopeArgs, &now, cursor, 21)) ||
		!strings.Contains(jobCall.sql, "WHERE "+consumptionJobScope) || !strings.Contains(jobCall.sql, "j.user_id=$1") ||
		!strings.Contains(jobCall.sql, "j.created_at >= $3") || !strings.Contains(jobCall.sql, "j.created_at < $4") ||
		!strings.Contains(jobCall.sql, "j.api_key_id=$5") || !strings.Contains(jobCall.sql, "j.offering_id=$6") ||
		!strings.Contains(jobCall.sql, "(j.created_at,j.id)<($7,$8::uuid)") ||
		!strings.Contains(jobCall.sql, "ORDER BY j.created_at DESC,j.id DESC LIMIT $9") ||
		strings.Contains(strings.ToLower(jobCall.sql), "prompt") || strings.Contains(jobCall.sql, "upstream_cost") ||
		strings.Contains(jobCall.sql, "available_after") || strings.Contains(jobCall.sql, "public_model_id") {
		t.Fatalf("jobs query must be owner-scoped and contain only public fields: %+v", jobCall)
	}
	wire, err := json.Marshal(items[0])
	if err != nil || items[0].OfferingID != offering || strings.Contains(string(wire), offering) || strings.Contains(string(wire), "offering_id") {
		t.Fatalf("offering UUID must be available internally but never written into task JSON: %s, %v", wire, err)
	}
}

func TestReadRepositoryUsageByType(t *testing.T) {
	const user = "00000000-0000-4000-8000-000000000001"
	m := &readMock{row: readRow{values: []any{"1.000001", "2.000002", "3.000003"}}}
	v, err := (readRepository{q: m}).usageByType(t.Context(), user)
	if err != nil || v != (ConsumptionByType{Text: "1.000001", Image: "2.000002", Video: "3.000003"}) {
		t.Fatalf("wrong usage distribution: %+v %v", v, err)
	}
	q := m.calls[0]
	if !reflect.DeepEqual(q.args, []any{user}) || !strings.Contains(q.sql, "WHERE user_id=$1") || !strings.Contains(q.sql, "charged_points-refunded_points") || !strings.Contains(q.sql, "'image_generation','image_edit'") {
		t.Fatalf("wrong scope or net usage calculation: %+v", q)
	}
}

func TestReadRepositoryBalanceAndTotals(t *testing.T) {
	const user = "00000000-0000-4000-8000-000000000001"
	m := &readMock{row: readRow{values: []any{"0.000000", "0.000000", int64(0)}}}
	repo := readRepository{q: m}
	balance, err := repo.balance(t.Context(), user)
	if err != nil || balance.Available != "0.000000" || balance.Reserved != "0.000000" || balance.Version != 0 ||
		!strings.Contains(m.calls[0].sql, "LEFT JOIN public.wallets") || !reflect.DeepEqual(m.calls[0].args, []any{user}) {
		t.Fatalf("zero-row balance: %+v %v %+v", balance, err, m.calls)
	}
	m.row = readRow{values: []any{true}}
	if exists, err := repo.userExists(t.Context(), user); err != nil || !exists || !reflect.DeepEqual(m.calls[1].args, []any{user}) {
		t.Fatalf("user existence: %v %v", exists, err)
	}
	m.row = readRow{values: []any{"3.000000", "5.000001", "2.000001"}}
	a, r, c, err := repo.totals(t.Context(), user)
	if err != nil || a != "3.000000" || r != "5.000001" || c != "2.000001" {
		t.Fatalf("six-place totals: %q %q %q: %v", a, r, c, err)
	}
	sql := m.calls[2].sql
	if !strings.Contains(sql, "sum(v.recovered_points)") || !strings.Contains(sql, "sum(j.charged_points-j.refunded_points)") ||
		strings.Count(sql, "::numeric(20,6)::text") != 2 || !strings.Contains(sql, "WHERE j.user_id=$1") ||
		!strings.Contains(sql, "WHERE r.user_id=$1") || !reflect.DeepEqual(m.calls[2].args, []any{user}) {
		t.Fatalf("totals accounting/scope changed: %+v", m.calls[2])
	}
}

func TestReadTransactionScopeStaysInService(t *testing.T) {
	consumption, err := os.ReadFile("consumption.go")
	if err != nil {
		t.Fatal(err)
	}
	repository, err := os.ReadFile("read_repository.go")
	if err != nil {
		t.Fatal(err)
	}
	service, err := os.ReadFile("service.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(consumption), "db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})") ||
		!strings.Contains(string(consumption), "readRepository{q: tx}") ||
		!strings.Contains(string(consumption), "defer tx.Rollback(ctx)") ||
		!strings.Contains(string(consumption), "tx.Commit(ctx)") ||
		strings.Contains(string(repository), "BeginTx(") ||
		!strings.Contains(string(service), "readRepository{q: s.pool}") {
		t.Fatal("history must read through one repeatable-read, read-only tx; balance remains a pool query")
	}
}
