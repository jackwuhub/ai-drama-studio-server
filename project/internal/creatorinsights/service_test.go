package creatorinsights

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

const testOwner = "00000000-0000-0000-0000-000000000001"
const testForeign = "00000000-0000-0000-0000-000000000002"
const testKey = "20000000-0000-0000-0000-000000000001"

func TestDetailsValidationAndCursorScope(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	q := DetailQuery{Kind: "points", Start: start, End: start.Add(24 * time.Hour), OfferingID: testForeign, KeyID: testKey, Limit: 20}
	if !validDetailQuery(q) {
		t.Fatal("valid 24h window rejected")
	}
	for _, mutate := range []func(*DetailQuery){
		func(q *DetailQuery) { q.End = q.End.Add(time.Second) },
		func(q *DetailQuery) { q.End = q.Start },
		func(q *DetailQuery) { q.Kind = "wallet" },
		func(q *DetailQuery) { q.KeyID = "bad" },
		func(q *DetailQuery) { q.OfferingID = "unsafe\x00" },
		func(q *DetailQuery) { q.ModelFilter = strings.Repeat("a", 64) }, // cannot supply both selectors
		func(q *DetailQuery) { q.OfferingID, q.ModelFilter = "", strings.Repeat("X", 64) },
		func(q *DetailQuery) { q.Limit = 101 },
	} {
		bad := q
		mutate(&bad)
		if validDetailQuery(bad) {
			t.Fatalf("invalid query was accepted: %#v", bad)
		}
	}
	scope := cursorScope(testOwner, q)
	cursor := encodeCursor(start, testKey, scope)
	if a, err := decodeCursor(cursor, scope, q.Start, q.End); err != nil || !a.at.Equal(start) || *a.id != testKey {
		t.Fatalf("valid cursor failed: %#v %v", a, err)
	}
	for _, changedScope := range []string{cursorScope(testForeign, q), cursorScope(testOwner, DetailQuery{Kind: "calls"}), "bad"} {
		if _, err := decodeCursor(cursor, changedScope, q.Start, q.End); !errors.Is(err, ErrInvalid) {
			t.Fatalf("unscoped cursor accepted: %v", err)
		}
	}
	for _, raw := range []string{"%", strings.Repeat("A", 161), encodeCursor(q.End, testKey, scope)} {
		if _, err := decodeCursor(raw, scope, q.Start, q.End); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid cursor accepted: %v", err)
		}
	}
}

func TestMediaExpiryAlertsCoverOnlyFinalDay(t *testing.T) {
	for _, required := range []string{
		"j.result_expires_at > statement_timestamp()",
		"j.result_expires_at <= statement_timestamp() + interval '1 day'",
	} {
		if !strings.Contains(alertsSQL, required) {
			t.Errorf("media expiry alert SQL missing %q", required)
		}
	}
	if strings.Contains(alertsSQL, "interval '10 minutes'") {
		t.Fatal("media expiry alert still uses the former short window")
	}
}

type noKeyQueryer struct{ queried bool }
type noKeyRow struct{}

func (noKeyRow) Scan(dest ...any) error {
	*dest[0].(*bool) = false
	return nil
}

func (q *noKeyQueryer) QueryRow(context.Context, string, ...any) pgx.Row { return noKeyRow{} }

func (q *noKeyQueryer) Query(context.Context, string, ...any) (pgx.Rows, error) {
	q.queried = true
	return nil, errors.New("unexpected read")
}

func TestDetailsRejectUnownedKeyBeforeRead(t *testing.T) {
	db := &noKeyQueryer{}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	_, err := (&Service{q: db}).Details(context.Background(), testOwner, DetailQuery{Kind: "calls", KeyID: testKey, Start: start, End: start.Add(time.Hour)})
	if !errors.Is(err, ErrKeyNotFound) || db.queried {
		t.Fatalf("foreign key reached detail query: %v", err)
	}
}
