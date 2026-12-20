package models

import (
	"context"
	"encoding/json"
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
		case **string:
			*p = v.(*string)
		case *bool:
			*p = v.(bool)
		case *[]byte:
			*p = v.([]byte)
		case *time.Time:
			*p = v.(time.Time)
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

func TestPublicModelListAndDetailUseBrandIconForOpaqueID(t *testing.T) {
	const id = "mdl-0123456789abcdef0123456789abcdef"
	const upstream = "gpt-private-deployment-name"
	now := time.Now()
	for _, tc := range []struct{ rawIcon, want string }{
		{"", "openai"}, {"https://example.test/unsafe.png", "openai"}, {"gemini.color", "gemini.color"},
	} {
		rows := func() pgx.Rows {
			return &publishedReviewRows{values: [][]any{{reviewedOfferingUUID, id, "Public model", "", "text", []byte(`{"n":1}`), "request", "two points", "2.000000", []byte(`{}`), now, []byte(`{}`), false, tc.rawIcon, upstream, []byte(nil), (*string)(nil)}}}
		}
		db := &publishedReviewDB{row: publishedReviewRow{value: true}, rows: rows()}
		store := PublicStore{repo: readRepository{db: db}}
		items, err := store.ListPublic(t.Context(), "", nil, now)
		if err != nil || len(items) != 1 || items[0].ID != id || items[0].Icon != tc.want {
			t.Fatalf("list projection: %+v, %v", items, err)
		}
		db.rows = rows()
		item, err := store.DetailPublic(t.Context(), id, now)
		if err != nil || item.ID != id || item.Icon != tc.want {
			t.Fatalf("detail projection: %+v, %v", item, err)
		}
		data, err := json.Marshal(item)
		if err != nil || strings.Contains(string(data), upstream) || strings.Contains(string(data), "upstream_model_id") {
			t.Fatalf("private identifier leaked: %s (%v)", data, err)
		}
	}
}
