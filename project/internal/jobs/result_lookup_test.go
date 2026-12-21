package jobs

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

const lookupJobID = "00000000-0000-0000-0000-000000000002"

type resultRow struct {
	value string
	err   error
}

func (r resultRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != 1 {
		return errors.New("wrong result projection width")
	}
	*dest[0].(*string) = r.value
	return nil
}

type mediaResultRow struct {
	values [3]string
	err    error
}

func (r mediaResultRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != len(r.values) {
		return errors.New("wrong media projection width")
	}
	for i, value := range r.values {
		*dest[i].(*string) = value
	}
	return nil
}

type resultDB struct {
	called bool
	query  string
	args   []any
	row    pgx.Row
}

func (db *resultDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	db.called, db.query, db.args = true, query, args
	return db.row
}

func TestResultLookupSQLConstrainsOwnerAndExpiryInDatabase(t *testing.T) {
	db := &resultDB{row: resultRow{value: "https://media.example/result.png"}}
	lookup := NewResultLookup(db)
	got, err := lookup.ForUser(owner, lookupJobID)(context.Background())
	if err != nil || got != "https://media.example/result.png" {
		t.Fatalf("lookup = %q, %v", got, err)
	}
	if !db.called || len(db.args) != 2 || db.args[0] != lookupJobID || db.args[1] != owner {
		t.Fatalf("missing bound job and authenticated owner: %#v", db.args)
	}
	if got := db.query; got != resultLookupSQL {
		t.Fatalf("lookup SQL changed: %q", got)
	}
	for _, clause := range []string{
		"j.id=$1::uuid AND j.user_id=$2::uuid",
		"j.status='succeeded'",
		"j.capability IN ('image_generation','image_edit','video_generation')",
		"j.result_reference IS NOT NULL",
		"btrim(j.result_reference)<>''",
		"j.result_expires_at > clock_timestamp()",
	} {
		if !strings.Contains(db.query, clause) {
			t.Errorf("SQL missing database-side predicate %q", clause)
		}
	}
	if strings.Contains(db.query, "SELECT *") {
		t.Fatal("lookup must project only the result reference")
	}
}

func TestResultLookupRejectsAnonymousAndInvalidUUIDBeforeQuery(t *testing.T) {
	for _, ids := range [][2]string{{"", lookupJobID}, {"anonymous", lookupJobID}, {owner, ""}, {owner, "' OR TRUE --"}} {
		db := &resultDB{row: resultRow{value: "https://media.example/result.png"}}
		got, err := NewResultLookup(db).Lookup(context.Background(), ids[0], ids[1])
		if got != "" || !errors.Is(err, ErrInvalid) || db.called {
			t.Errorf("ids %q: result %q, error %v, query called %v", ids, got, err, db.called)
		}
	}
}

func TestResultLookupDeniesForeignExpiredAndMissingResult(t *testing.T) {
	// PostgreSQL returns no row for a foreign owner, an expired reference,
	// an absent result, a failed status or an unsupported capability. The
	// same failure is surfaced for each; no second unscoped query occurs.
	for _, reason := range []string{"foreign owner", "expired", "no result", "failed", "unsupported capability"} {
		t.Run(reason, func(t *testing.T) {
			db := &resultDB{row: resultRow{err: pgx.ErrNoRows}}
			got, err := NewResultLookup(db).Lookup(context.Background(), owner, lookupJobID)
			if got != "" || !errors.Is(err, ErrNotFound) || !db.called {
				t.Fatalf("result %q, error %v, called %v", got, err, db.called)
			}
		})
	}
	for _, row := range []pgx.Row{resultRow{value: ""}, resultRow{value: " \t"}, resultRow{err: errors.New("database failed")}, malformedResultRow{}} {
		db := &resultDB{row: row}
		if got, err := NewResultLookup(db).Lookup(context.Background(), owner, lookupJobID); got != "" || !errors.Is(err, ErrNotFound) {
			t.Fatalf("unexpected result %q, error %v", got, err)
		}
	}
}

type malformedResultRow struct{}

func (malformedResultRow) Scan(dest ...any) error { return errors.New("malformed database value") }

func TestResultLookupNilDBFailsClosed(t *testing.T) {
	var typedNil *resultDB
	for _, lookup := range []*ResultLookup{nil, NewResultLookup(nil), NewResultLookup(typedNil)} {
		got, err := lookup.Lookup(context.Background(), owner, lookupJobID)
		if got != "" || !errors.Is(err, ErrNotFound) {
			t.Fatalf("nil DB result %q, error %v", got, err)
		}
	}
	if got, err := NewResultLookup(&resultDB{}).Lookup(context.Background(), owner, lookupJobID); got != "" || !errors.Is(err, ErrNotFound) {
		t.Fatalf("nil row result %q, error %v", got, err)
	}
}

func TestLookupMediaSingleOwnerScopedProjection(t *testing.T) {
	const offering = "33333333-3333-4333-8333-333333333333"
	db := &resultDB{row: mediaResultRow{values: [3]string{"https://media.example/result.png", offering, "image_edit"}}}
	result, err := NewResultLookup(db).LookupMedia(context.Background(), owner, lookupJobID)
	if err != nil || result != (MediaResult{Reference: "https://media.example/result.png", OfferingID: offering, Capability: "image_edit"}) {
		t.Fatalf("result = %#v, %v", result, err)
	}
	if !db.called || len(db.args) != 2 || db.args[0] != lookupJobID || db.args[1] != owner {
		t.Fatalf("missing bound job and authenticated owner: %#v", db.args)
	}
	if got := db.query; got != resultLookupMediaSQL {
		t.Fatalf("media lookup SQL changed: %q", got)
	}
	for _, clause := range []string{
		"SELECT j.result_reference,j.offering_id::text,j.capability",
		"FROM public.generation_jobs j",
		"j.id=$1::uuid AND j.user_id=$2::uuid",
		"j.status='succeeded'",
		"j.capability IN ('image_generation','image_edit','video_generation')",
		"j.result_reference IS NOT NULL AND btrim(j.result_reference)<>''",
		"j.result_expires_at > clock_timestamp()",
	} {
		if !strings.Contains(db.query, clause) {
			t.Errorf("SQL missing database-side clause %q", clause)
		}
	}
	if strings.Contains(db.query, "SELECT *") || strings.Contains(db.query, "public_model_id") {
		t.Fatal("media lookup must project only the three requested fields")
	}
}

func TestLookupMediaRejectsInvalidIDsBeforeQuery(t *testing.T) {
	for _, ids := range [][2]string{{"", lookupJobID}, {"anonymous", lookupJobID}, {owner, ""}, {owner, "' OR TRUE --"}} {
		db := &resultDB{row: mediaResultRow{values: [3]string{"https://media.example/a.png", "image-v1", "image_edit"}}}
		got, err := NewResultLookup(db).LookupMedia(context.Background(), ids[0], ids[1])
		if got != (MediaResult{}) || !errors.Is(err, ErrInvalid) || db.called {
			t.Errorf("ids %q: result %#v, error %v, query called %v", ids, got, err, db.called)
		}
	}
}

func TestLookupMediaDeniesForeignExpiredAndMalformedIdentically(t *testing.T) {
	for _, reason := range []string{"foreign owner", "expired", "no result", "failed status", "non-media capability"} {
		t.Run(reason, func(t *testing.T) {
			db := &resultDB{row: mediaResultRow{err: pgx.ErrNoRows}}
			got, err := NewResultLookup(db).LookupMedia(context.Background(), owner, lookupJobID)
			if got != (MediaResult{}) || err != ErrNotFound || !db.called {
				t.Fatalf("result %#v, error %v, called %v", got, err, db.called)
			}
		})
	}
	for _, row := range []pgx.Row{
		mediaResultRow{values: [3]string{" ", "public-image", "image_edit"}},
		mediaResultRow{values: [3]string{"https://media.example/a.png", " ", "image_edit"}},
		mediaResultRow{values: [3]string{"https://media.example/a.png", "public-image", "text"}},
		mediaResultRow{err: errors.New("database failed")},
	} {
		got, err := NewResultLookup(&resultDB{row: row}).LookupMedia(context.Background(), owner, lookupJobID)
		if got != (MediaResult{}) || err != ErrNotFound {
			t.Fatalf("result %#v, error %v", got, err)
		}
	}
	var typedNil *resultDB
	for _, lookup := range []*ResultLookup{nil, NewResultLookup(nil), NewResultLookup(typedNil), NewResultLookup(&resultDB{})} {
		got, err := lookup.LookupMedia(context.Background(), owner, lookupJobID)
		if got != (MediaResult{}) || err != ErrNotFound {
			t.Fatalf("nil DB/row result %#v, error %v", got, err)
		}
	}
}
