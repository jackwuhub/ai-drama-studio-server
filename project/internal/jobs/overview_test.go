package jobs

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestUserOverviewBindsOwnerLocalDateAndNow(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		now                   time.Time
		days                  int
		zone, wantZone, first string
	}{
		{"Shanghai after midnight", time.Date(2026, 12, 18, 16, 30, 0, 0, time.UTC), 7, "Asia/Shanghai", "Asia/Shanghai", "2026-12-13"},
		{"omitted zone defaults to Shanghai", time.Date(2026, 12, 18, 16, 30, 0, 0, time.UTC), 30, "", "Asia/Shanghai", "2026-11-20"},
		{"New York spring DST", time.Date(2026, 3, 9, 4, 30, 0, 0, time.UTC), 7, "America/New_York", "America/New_York", "2026-03-03"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := &mockQueryer{rows: &mockReadRows{values: []mockReadRow{{tc.first, int64(1), int64(2), int64(3), "123456789012345.000001", "123456789012345.000002", "-0.000001"}}}}
			s := NewWithQueryer(&pgxpool.Pool{}, q)
			got, err := s.userOverviewAt(context.Background(), owner, tc.days, tc.zone, tc.now)
			want := Overview{Days: []OverviewDay{{tc.first, 1, 2, 3, "123456789012345.000001", "123456789012345.000002", "-0.000001"}}}
			if err != nil || !reflect.DeepEqual(got, want) || !q.rows.closed {
				t.Fatalf("overview: %+v, %v; rows closed=%v", got, err, q.rows.closed)
			}
			first, err := time.Parse(time.DateOnly, tc.first)
			if err != nil {
				t.Fatal(err)
			}
			if q.calls != 1 || q.query != userOverviewSQL || !reflect.DeepEqual(q.args, []any{owner, tc.days, first, tc.wantZone, tc.now}) {
				t.Fatalf("unexpected overview query %q with %v", q.query, q.args)
			}
		})
	}
}

func TestUserOverviewRejectsInvalidFiltersBeforeQuery(t *testing.T) {
	q := &mockQueryer{}
	s := NewWithQueryer(&pgxpool.Pool{}, q)
	for _, tc := range []struct {
		owner string
		days  int
		zone  string
	}{
		{"not-an-id", 7, "UTC"},
		{owner, 0, "UTC"},
		{owner, 31, "UTC"},
		{owner, 7, "Local"},
		{owner, 7, "Mars/Olympus_Mons"},
		{owner, 7, "../../../etc/passwd"},
		{owner, 30, "+07:00"},
		{owner, 7, strings.Repeat("a", 129)},
	} {
		if _, err := s.UserOverview(context.Background(), tc.owner, tc.days, tc.zone); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted invalid input %+v: %v", tc, err)
		}
	}
	if q.calls != 0 {
		t.Fatal("invalid input reached database")
	}
}
