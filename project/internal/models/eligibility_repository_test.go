package models

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type eligibilityRows struct {
	closed bool
}

type eligibleEmptyRows struct {
	closed bool
}

func (r *eligibleEmptyRows) Close()                                       { r.closed = true }
func (r *eligibleEmptyRows) Err() error                                   { return nil }
func (r *eligibleEmptyRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *eligibleEmptyRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *eligibleEmptyRows) Next() bool                                   { return false }
func (r *eligibleEmptyRows) Scan(...any) error                            { return errors.New("unexpected scan") }
func (r *eligibleEmptyRows) Values() ([]any, error)                       { return nil, nil }
func (r *eligibleEmptyRows) RawValues() [][]byte                          { return nil }
func (r *eligibleEmptyRows) Conn() *pgx.Conn                              { return nil }

func (r *eligibilityRows) Close()                                       { r.closed = true }
func (r *eligibilityRows) Err() error                                   { return nil }
func (r *eligibilityRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *eligibilityRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *eligibilityRows) Next() bool                                   { return false }
func (r *eligibilityRows) Scan(...any) error                            { return errors.New("unexpected scan") }
func (r *eligibilityRows) Values() ([]any, error)                       { return nil, nil }
func (r *eligibilityRows) RawValues() [][]byte                          { return nil }
func (r *eligibilityRows) Conn() *pgx.Conn                              { return nil }

type eligibilityDB struct {
	row       pgx.Row
	rows      *eligibilityRows
	rowSQL    string
	querySQL  string
	rowArgs   []any
	queryArgs []any
}

func (d *eligibilityDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	d.rowSQL, d.rowArgs = sql, args
	return d.row
}
func (d *eligibilityDB) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	d.querySQL, d.queryArgs = sql, args
	return d.rows, nil
}

type eligibleDB struct {
	availability pgx.Row
	rows         *eligibleEmptyRows
	rowSQL       string
	querySQL     string
	rowArgs      []any
	queryArgs    []any
}

func (d *eligibleDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	if sql == currentConfigurationAvailabilityQuery {
		return availabilityRow{available: false}
	}
	d.rowSQL, d.rowArgs = sql, args
	return d.availability
}
func (d *eligibleDB) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	d.querySQL, d.queryArgs = sql, args
	return d.rows, nil
}

func TestEligibilityRepositoryKeepsReviewGuardAndPredicate(t *testing.T) {
	at := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)
	db := &eligibleDB{availability: availabilityRow{available: true}, rows: &eligibleEmptyRows{}}
	ids, err := EligibleIDs(context.Background(), db, []string{"00000000-0000-4000-8000-000000000001"}, at)
	if err != nil || len(ids) != 0 {
		t.Fatalf("empty eligible result=%v err=%v", ids, err)
	}
	if db.rowSQL != activationAvailabilityQuery || len(db.rowArgs) != 0 {
		t.Fatalf("availability query mismatch: sql=%q args=%#v", db.rowSQL, db.rowArgs)
	}
	if !db.rows.closed {
		t.Fatal("eligibility query rows were not closed")
	}
	if !strings.Contains(db.querySQL, ` AND o.id=ANY(($2::text[])::uuid[])`) || len(db.queryArgs) != 2 || db.queryArgs[0] != at {
		t.Fatalf("eligibility query or args changed: %q %#v", db.querySQL, db.queryArgs)
	}
	for _, required := range []string{"r ON r.decision='approved'", "r.usage_reconciled AND r.result_verified", "p.pricing_rule=r.reviewed_pricing_rule", "r.max_points IS NOT NULL"} {
		if !strings.Contains(db.querySQL, required) {
			t.Errorf("eligibility predicate omitted %q", required)
		}
	}
}
