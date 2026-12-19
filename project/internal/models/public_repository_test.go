package models

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type publishedReviewRows struct {
	values [][]any
	closed bool
	index  int
}

func (r *publishedReviewRows) Close()                                       { r.closed = true }
func (r *publishedReviewRows) Err() error                                   { return nil }
func (r *publishedReviewRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *publishedReviewRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *publishedReviewRows) Next() bool {
	if r.index >= len(r.values) {
		return false
	}
	r.index++
	return true
}
func (r *publishedReviewRows) Scan(dest ...any) error {
	values := r.values[r.index-1]
	if len(dest) != len(values) {
		return errors.New("projection width")
	}
	for i, v := range values {
		switch p := dest[i].(type) {
		case *string:
			*p = v.(string)
		case *bool:
			*p = v.(bool)
		default:
			return errors.New("unsupported scan")
		}
	}
	return nil
}
func (r *publishedReviewRows) Values() ([]any, error) { return nil, errors.New("unused") }
func (r *publishedReviewRows) RawValues() [][]byte    { return nil }
func (r *publishedReviewRows) Conn() *pgx.Conn        { return nil }

type publishedReviewRow struct {
	value bool
	err   error
}

func (r publishedReviewRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*dest[0].(*bool) = r.value
	return nil
}

type publishedReviewDB struct {
	row                pgx.Row
	rows               pgx.Rows
	rowSQL, querySQL   string
	rowArgs, queryArgs []any
}

func (d *publishedReviewDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	d.rowSQL, d.rowArgs = sql, args
	return d.row
}
func (d *publishedReviewDB) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	d.querySQL, d.queryArgs = sql, args
	return d.rows, nil
}

func TestPublicRepositoryPublishedReviewGapsParametersAndProjection(t *testing.T) {
	rawRows := &publishedReviewRows{values: [][]any{{reviewedOfferingUUID, "public-id", true, true, true, true, true, true}}}
	db := &publishedReviewDB{rows: rawRows}
	repo := readRepository{db: db}
	when := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)
	items, err := repo.listPublishedReviewGaps(context.Background(), when, 13)
	if err != nil || len(items) != 1 || !reflect.DeepEqual(items[0].Missing, missingReviewFields) {
		t.Fatalf("review gaps=%+v err=%v", items, err)
	}
	if db.querySQL != publishedReviewQuery || !reflect.DeepEqual(db.queryArgs, []any{when, 13}) || !rawRows.closed {
		t.Fatalf("review gap query args/close: sql=%q args=%#v closed=%v", db.querySQL, db.queryArgs, rawRows.closed)
	}
	for _, forbidden := range []string{"source_scope,", "upstream_model_id,", "pricing_rule,", "evidence_summary,"} {
		if strings.Contains(db.querySQL, forbidden) {
			t.Errorf("review gap projection leaks %q", forbidden)
		}
	}
}

func TestPublicRepositoryReviewMigrationGuard(t *testing.T) {
	db := &publishedReviewDB{row: publishedReviewRow{value: true}}
	available, err := (readRepository{db: db}).reviewMigrationAvailable(context.Background())
	if err != nil || !available || db.rowSQL != publishedReviewAvailabilityQuery {
		t.Fatalf("migration availability=%v err=%v sql=%q", available, err, db.rowSQL)
	}
	db = &publishedReviewDB{row: publishedReviewRow{err: errors.New("query failed")}}
	_, err = (readRepository{db: db}).reviewMigrationAvailable(context.Background())
	if err == nil {
		t.Fatal("migration guard query error was ignored")
	}
}
