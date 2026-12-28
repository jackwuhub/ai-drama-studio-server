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

func TestStatusCountQueriesShareScopeButNotStatusOrPagination(t *testing.T) {
	for _, tc := range []struct {
		list, counts, filters, group string
	}{
		{userListSQL, userStatusCountsSQL, userListScopeSQL, userPublicStatusSQL},
		{adminListSQL, adminStatusCountsSQL, adminListScopeSQL, adminTaskFilterStatusSQL},
	} {
		if !strings.Contains(tc.list, tc.filters) || !strings.Contains(tc.counts, tc.filters) {
			t.Fatalf("list and status count scopes differ: %s / %s", tc.list, tc.counts)
		}
		for _, excluded := range []string{"j.status=$", "(j.created_at,j.id)<", "LIMIT", "ORDER BY", "upstream.net_usd"} {
			if strings.Contains(tc.counts, excluded) {
				t.Errorf("counts query depends on page or status: %q in %s", excluded, tc.counts)
			}
		}
		if !strings.Contains(tc.counts, "GROUP BY "+tc.group) {
			t.Errorf("unexpected status grouping: %s", tc.counts)
		}
	}
}

func TestAdminDeliveredFilterDoesNotDependOnSettlement(t *testing.T) {
	if !strings.Contains(adminTaskFilterStatusSQL, "WHEN job_state.delivery_status='delivered' THEN 'succeeded'") ||
		!strings.Contains(adminListSQL, adminTaskFilterStatusSQL+`=$7`) ||
		!strings.Contains(adminListSQL, `job_state.settlement_status=$11`) {
		t.Fatal("delivery and billing must be independently filterable")
	}
}

func TestSettledFilterExcludesNotApplicable(t *testing.T) {
	for _, query := range []string{adminListSQL, adminStatusCountsSQL} {
		if !strings.Contains(query, "<>'settled' OR") ||
			!strings.Contains(query, "job_state.settlement_status='not_applicable' AND job_state.delivery_status='failed'") ||
			!strings.Contains(query, "job_state.settlement_status IN ('awaiting_evidence','awaiting_bill','pending')") {
			t.Fatal("billing filters must distinguish settled and not applicable while grouping pending states")
		}
	}
}

func TestUserInProgressFilterLeavesStatusCountsRaw(t *testing.T) {
	q := &mockQueryer{rows: &mockReadRows{}, countRows: []mockReadRow{
		{"reserved", int64(2)}, {"settlement_pending", int64(3)}, {"submit_unknown", int64(4)},
	}}
	s := NewWithQueryer(&pgxpool.Pool{}, q)
	p, err := s.UserList(context.Background(), owner, UserFilter{Status: "in_progress"}, "", 1)
	if err != nil || !reflect.DeepEqual(p.StatusCounts, map[string]int64{"reserved": 2, "settlement_pending": 3, "submit_unknown": 4}) {
		t.Fatalf("raw counts changed with alias: %+v, %v", p, err)
	}
	if !strings.Contains(q.query, "($7='in_progress' AND "+runningMediaSQL+")") || q.args[6] != "in_progress" {
		t.Fatalf("incorrect in_progress scope: %s / %v", q.query, q.args)
	}
	if _, err := s.AdminList(context.Background(), AdminFilter{Status: "in_progress"}, "", 1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("admin must not accept user status alias: %v", err)
	}
}

func TestUserJobSummaryUsesOwnerTypeAndKeyButNotSelectedCard(t *testing.T) {
	const key = "00000000-0000-4000-8000-000000000005"
	q := &mockQueryer{rows: &mockReadRows{}, countRows: []mockReadRow{{"succeeded", int64(4)}}, detail: mockReadRow{int64(10), int64(2), int64(4), int64(1)}}
	s := NewWithQueryer(&pgxpool.Pool{}, q)
	f := UserFilter{Type: "media", DownloadAvailable: true, APIKeyID: key, IncludeSummary: true}
	p, err := s.UserList(t.Context(), owner, f, "", 20)
	want := GenerationSummary{All: 10, InProgress: 2, DownloadAvailable: 4, Unfinished: 1}
	if err != nil || p.Summary == nil || *p.Summary != want {
		t.Fatalf("unexpected summary: %+v %v", p, err)
	}
	if q.query != userKeyListSQL || q.args[7] != key || q.detailQuery != userGenerationSummarySQL || !reflect.DeepEqual(q.detailArgs, []any{owner, "media", key}) {
		t.Fatalf("summary filtered by selected card or list not key scoped: %s %v / %s %v", q.query, q.args, q.detailQuery, q.detailArgs)
	}
	stamp := time.Now().UTC()
	cursor := encodeCursor(stamp, owner, userCursorScope(owner, f))
	f.APIKeyID = "none"
	if _, err := s.UserList(t.Context(), owner, f, cursor, 20); !errors.Is(err, ErrInvalid) {
		t.Fatalf("cross-Key cursor accepted: %v", err)
	}
}

func TestUserGenerationStatusCountsAcrossPagesAndEmptySelection(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	id := "00000000-0000-0000-0000-000000000012"
	olderID := "00000000-0000-0000-0000-000000000011"
	makeRow := func(id string, created time.Time) mockReadRow {
		return mockReadRow{id, "image_edit", "model", "succeeded", "1", created, now, true, (*string)(nil), "0", (*string)(nil), "0.000000", "demo-edit", "", "available", &now, []byte(nil), "delivered", "settled"}
	}
	older := makeRow(olderID, now.Add(-time.Minute))
	q := &mockQueryer{
		rows:      &mockReadRows{values: []mockReadRow{makeRow(id, now), older}},
		countRows: []mockReadRow{{"succeeded", int64(10)}, {"settlement_pending", int64(4)}},
	}
	s := NewWithQueryer(&pgxpool.Pool{}, q)
	f := UserFilter{Type: "media", Status: "succeeded", DownloadAvailable: true}
	wantCounts := map[string]int64{"succeeded": 10, "settlement_pending": 4}
	first, err := s.UserList(ctx, owner, f, "", 1)
	if err != nil || len(first.Items) != 1 || first.Items[0].ID != id || first.NextCursor == "" || !reflect.DeepEqual(first.StatusCounts, wantCounts) {
		t.Fatalf("first page: %+v, %v", first, err)
	}
	if q.countQuery != userStatusCountsSQL || !reflect.DeepEqual(q.countArgs, []any{owner, "media", true}) || q.args[6] != "succeeded" || !strings.Contains(q.countQuery, "WHEN $2='media' THEN j.capability IN ('image_generation','image_edit','video_generation')") {
		t.Fatalf("unexpected count scope or row selection: %q %v / %v", q.countQuery, q.countArgs, q.args)
	}
	q.rows = &mockReadRows{values: []mockReadRow{older}}
	next, err := s.UserList(ctx, owner, f, first.NextCursor, 1)
	if err != nil || len(next.Items) != 1 || next.Items[0].ID != olderID || next.NextCursor != "" || !reflect.DeepEqual(next.StatusCounts, wantCounts) {
		t.Fatalf("second page: %+v, %v", next, err)
	}
	f.Status = "failed"
	if _, err := s.UserList(ctx, owner, f, first.NextCursor, 1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("changed-status cursor accepted: %v", err)
	}
	q.rows = &mockReadRows{}
	empty, err := s.UserList(ctx, owner, f, "", 1)
	if err != nil || len(empty.Items) != 0 || empty.NextCursor != "" || !reflect.DeepEqual(empty.StatusCounts, wantCounts) {
		t.Fatalf("empty selected status erased counts: %+v, %v", empty, err)
	}
}

func TestAdminGenerationStatusCountsApplyNonStatusFilters(t *testing.T) {
	from := time.Now().UTC()
	to := from.Add(time.Hour)
	f := AdminFilter{Username: "Example_1", ModelID: "Vendor/Model+1", Type: "video", Status: "failed", From: &from, To: &to}
	q := &mockQueryer{rows: &mockReadRows{}, countRows: []mockReadRow{{"succeeded", int64(3)}}}
	s := NewWithQueryer(&pgxpool.Pool{}, q)
	p, err := s.AdminList(context.Background(), f, "", 1)
	if err != nil || len(p.Items) != 0 || !reflect.DeepEqual(p.StatusCounts, map[string]int64{"succeeded": 3}) {
		t.Fatalf("empty selected status erased counts: %+v, %v", p, err)
	}
	if q.countQuery != adminStatusCountsSQL || !strings.Contains(q.countQuery, "n.call_name=$5") ||
		!reflect.DeepEqual(q.countArgs, []any{f.Username, f.Type, f.From, f.To, f.ModelID, f.OfferingID, f.SettlementStatus, f.NeedsReview, f.TaskID}) || q.args[4] != f.ModelID || q.args[6] != "failed" {
		t.Fatalf("unexpected count scope or row selection: %q %v / %v", q.countQuery, q.countArgs, q.args)
	}
}

func TestAdminOfferingCursorDoesNotCrossOfferingsOrNameFilter(t *testing.T) {
	const first = "00000000-0000-4000-8000-000000000005"
	const second = "00000000-0000-4000-8000-000000000006"
	f := AdminFilter{OfferingID: first}
	cursor := encodeCursor(time.Now(), owner, adminCursorScope(f))
	for _, other := range []AdminFilter{{OfferingID: second}, {ModelID: first}, {}, {OfferingID: first, NeedsReview: true}, {OfferingID: first, SettlementStatus: "awaiting_bill"}} {
		if _, err := page(cursor, 20, adminCursorScope(other)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("cursor from offering accepted in different scope %+v: %v", other, err)
		}
	}
}

func TestAdminTaskIDFilterAndCursor(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000123"
	f := AdminFilter{TaskID: id}
	q := &mockQueryer{rows: &mockReadRows{}, countRows: []mockReadRow{}}
	s := NewWithQueryer(&pgxpool.Pool{}, q)
	if _, err := s.AdminList(context.Background(), f, "", 20); err != nil {
		t.Fatal(err)
	}
	if q.countArgs[8] != id || q.args[12] != id ||
		!strings.Contains(q.countQuery, "j.id=NULLIF($9::text,'')::uuid") ||
		!strings.Contains(q.query, "j.id=NULLIF($13::text,'')::uuid") {
		t.Fatalf("task ID missing from list or count: %v / %v", q.countArgs, q.args)
	}
	cursor := encodeCursor(time.Now(), id, adminCursorScope(f))
	if _, err := page(cursor, 20, adminCursorScope(AdminFilter{})); !errors.Is(err, ErrInvalid) {
		t.Fatalf("task cursor accepted without task filter: %v", err)
	}
	if _, err := s.AdminList(context.Background(), AdminFilter{TaskID: "invalid"}, "", 20); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid task ID accepted: %v", err)
	}
}
