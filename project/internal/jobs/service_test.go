package jobs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/jobstate"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const owner = "00000000-0000-0000-0000-000000000001"

func TestOwnerScopedSQLAndSafeProjection(t *testing.T) {
	for _, query := range []string{userListSQL, baseDetailSQL, userDetailSQL} {
		if !strings.Contains(query, "j.user_id=") || !strings.Contains(query, "image_generation','image_edit','video_generation") {
			t.Fatalf("owner or media constraint missing: %s", query)
		}
		if !strings.Contains(query, "NULLIF(j.result_reference,'') IS NOT NULL") || strings.Contains(strings.ReplaceAll(query, publishedResultSQL, ""), "result_reference") {
			t.Error("result reference must only contribute to the availability boolean")
		}
		for _, forbidden := range []string{"upstream_task_id", "upstream_request_id", "public_input_summary", "pricing_rule", "upstream_reference", "applied_content", "SELECT *"} {
			if strings.Contains(strings.ReplaceAll(strings.ReplaceAll(query, jobstate.TextLedgerDelivery, ""), modelIdentityColumns, ""), forbidden) {
				t.Errorf("query exposes %s", forbidden)
			}
		}
	}
	for _, query := range []string{userListSQL, keyDetailSQL} {
		for _, forbidden := range []string{"validated_parameters", "media_request_settings", "observed_result", "usage_dimensions"} {
			if strings.Contains(strings.SplitN(strings.ReplaceAll(query, publishedResultSQL, ""), " FROM public.generation_jobs j", 2)[0], forbidden) {
				t.Errorf("list/key query must not project detail evidence: %s", forbidden)
			}
		}
	}
	if !strings.Contains(userListSQL, "j.user_id=$1::uuid") || !strings.Contains(userDetailSQL, "j.id=$1::uuid AND j.user_id=$2::uuid") {
		t.Fatal("ownership must be constrained by bound SQL arguments before pagination")
	}
	// The narrowly scoped boolean match can inspect private identity and price
	// evidence, but the list still may not return it as projected data.
	adminProjection := strings.ReplaceAll(adminListSQL, jobstate.XiaoxiaoLegacyAuthorizationMatch, "")
	for _, forbidden := range []string{"result_reference", "upstream_task_id", "upstream_request_id", "public_input_summary", "validated_parameters", "pricing_rule", "upstream_reference", "applied_content", "SELECT *"} {
		if strings.Contains(strings.ReplaceAll(strings.ReplaceAll(adminProjection, jobstate.TextLedgerDelivery, ""), modelIdentityColumns, ""), forbidden) {
			t.Errorf("admin projection exposes %s", forbidden)
		}
	}
	for _, v := range []any{Generation{ID: owner, Model: "<script>alert(1)</script>"}, AdminJob{Username: "user", Model: "<script>alert(1)</script>"}} {
		body, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			t.Fatal(err)
		}
		_, admin := v.(AdminJob)
		for field := range fields {
			if strings.HasPrefix(field, "upstream_") && (!admin || field != "upstream_consume_raw" && field != "upstream_refund_raw" && field != "upstream_net_usd") {
				t.Errorf("unexpected upstream field %s in %s", field, body)
			}
		}
		for _, secret := range []string{"result_reference", "url", "prompt", "skill", "cost", "input_summary", "reason", "operator_id"} {
			if strings.Contains(strings.ToLower(string(body)), secret) {
				t.Errorf("secret field %s in %s", secret, body)
			}
		}
		if strings.Contains(string(body), "<script>") {
			t.Errorf("HTML not escaped: %s", body)
		}
	}
}

func TestFiltersAndNoUnvalidatedID(t *testing.T) {
	for _, v := range []string{"-1", "100001", "1 OR 1=1", "1%", "1234567"} {
		if _, err := page(v, 20, userCursorScope(owner, UserFilter{})); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted cursor %q", v)
		}
	}
	for _, v := range []string{"bad%", "a' OR true --", strings.Repeat("a", 33)} {
		if validAdminFilter(AdminFilter{Username: v}) {
			t.Errorf("accepted username %q", v)
		}
	}
	for _, v := range []string{" model", "model suffix", "model\x00", "model\xff", strings.Repeat("a", 161)} {
		if validAdminFilter(AdminFilter{ModelID: v}) {
			t.Errorf("accepted model ID %q", v)
		}
	}
	for _, v := range []string{"", "Vendor/Model+v1", "Model_v1.2:fast", strings.Repeat("a", 160)} {
		if !validAdminFilter(AdminFilter{ModelID: v}) {
			t.Errorf("rejected model ID %q", v)
		}
	}
	for _, v := range []string{"all", "image;DROP TABLE"} {
		if _, err := New(nil).UserList(context.Background(), owner, UserFilter{Type: v}, "", 20); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted type %q", v)
		}
	}
	if _, err := New(nil).UserDetail(context.Background(), owner, "' OR true --"); !errors.Is(err, ErrInvalid) {
		t.Fatal("invalid UUID accepted")
	}
	if validAdminFilter(AdminFilter{Status: "anything"}) {
		t.Fatal("unknown status accepted")
	}
	now := time.Now()
	if validAdminFilter(AdminFilter{From: &now, To: &now}) {
		t.Fatal("empty range accepted")
	}
}

func TestKeysetCursorValidationAndRoundTrip(t *testing.T) {
	stamp := time.Date(2026, 12, 15, 8, 30, 12, 123456000, time.UTC)
	id := "12345678-1234-1234-1234-123456789abc"
	scope := userCursorScope(owner, UserFilter{Type: "image"})
	encoded := encodeCursor(stamp, id, scope)
	if strings.ContainsAny(encoded, "+/=") {
		t.Fatalf("cursor must be unpadded base64url: %s", encoded)
	}
	if len(encoded) > maxCursorLength {
		t.Fatalf("encoded cursor exceeds maximum length: %d", len(encoded))
	}
	anchor, err := page(encoded, 20, scope)
	if err != nil || anchor == nil || !anchor.createdAt.Equal(stamp) || anchor.id != id {
		t.Fatalf("round trip: %+v, %v", anchor, err)
	}
	if a, err := page("", 100, scope); err != nil || a != nil {
		t.Fatalf("empty cursor: %+v, %v", a, err)
	}
	for _, limit := range []int{-1, 0, 101} {
		if _, err := page("", limit, scope); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted limit %d", limit)
		}
	}
	badPayloads := []string{
		"v0|" + stamp.Format(time.RFC3339Nano) + "|" + id,
		"v1|not-a-time|" + id,
		"v1|2026-12-15T08:30:12+00:00|" + id,
		"v1|" + stamp.Format(time.RFC3339Nano) + "|not-a-uuid",
		"v1|" + stamp.Format(time.RFC3339Nano) + "|" + strings.ToUpper(id),
		"v1|" + stamp.Format(time.RFC3339Nano) + "|" + id + "|extra",
		"v2|user|" + scope.digest + "|not-a-time|" + id,
		"v2|user|" + scope.digest + "|2026-12-15T08:30:12+00:00|" + id,
		"v2|user|" + scope.digest + "|" + stamp.Format(time.RFC3339Nano) + "|not-a-uuid",
		"v2|user|" + scope.digest + "|" + stamp.Format(time.RFC3339Nano) + "|" + strings.ToUpper(id),
		"v2|user|" + scope.digest + "|" + stamp.Format(time.RFC3339Nano) + "|" + id + "|extra",
	}
	for _, payload := range badPayloads {
		bad := base64.RawURLEncoding.EncodeToString([]byte(payload))
		if _, err := page(bad, 20, scope); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted payload %q", payload)
		}
	}
	for _, bad := range []string{"20", encoded + "=", encoded + "!", strings.Repeat("a", maxCursorLength+1)} {
		if _, err := page(bad, 20, scope); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted malformed cursor %q", bad)
		}
	}
}

func TestCursorScopes(t *testing.T) {
	stamp := time.Date(2026, 12, 15, 8, 30, 12, 123456789, time.UTC)
	id := "12345678-1234-1234-1234-123456789abc"
	otherOwner := "00000000-0000-0000-0000-000000000002"
	userScope := userCursorScope(owner, UserFilter{Type: "image"})
	userToken := encodeCursor(stamp, id, userScope)
	if anchor, err := page(userToken, 20, userCursorScope(strings.ToUpper(owner), UserFilter{Type: "image"})); err != nil || anchor == nil || anchor.id != id {
		t.Fatalf("equivalent owner spelling rejected: %+v, %v", anchor, err)
	}
	from := stamp.Add(-time.Hour)
	to := stamp.Add(time.Hour)
	filter := AdminFilter{Username: "Example_1", Type: "image", Status: "running", From: &from, To: &to}
	adminScope := adminCursorScope(filter)
	adminToken := encodeCursor(stamp, id, adminScope)
	if anchor, err := page(adminToken, 20, adminScope); err != nil || anchor == nil || !anchor.createdAt.Equal(stamp) || anchor.id != id {
		t.Fatalf("admin scope roundtrip: %+v, %v", anchor, err)
	}
	sameInstant := from.In(time.FixedZone("offset", 3600))
	filterCaseAndZone := filter
	filterCaseAndZone.Username = "example_1"
	filterCaseAndZone.From = &sameInstant
	if _, err := page(adminToken, 20, adminCursorScope(filterCaseAndZone)); err != nil {
		t.Fatalf("equivalent normalized admin filter rejected: %v", err)
	}
	for name, scope := range map[string]cursorScope{
		"different owner":     userCursorScope(otherOwner, UserFilter{Type: "image"}),
		"different user kind": userCursorScope(owner, UserFilter{Type: "video"}),
		"status selected":     userCursorScope(owner, UserFilter{Type: "image", Status: "running"}),
		"downloadable":        userCursorScope(owner, UserFilter{Type: "image", DownloadAvailable: true}),
		"admin domain":        adminCursorScope(AdminFilter{}),
	} {
		if _, err := page(userToken, 20, scope); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s accepted user token: %v", name, err)
		}
	}
	for name, changed := range map[string]AdminFilter{
		"username": {Username: "Other", Type: filter.Type, Status: filter.Status, From: filter.From, To: filter.To},
		"type":     {Username: filter.Username, Type: "video", Status: filter.Status, From: filter.From, To: filter.To},
		"status":   {Username: filter.Username, Type: filter.Type, Status: "failed", From: filter.From, To: filter.To},
		"from":     {Username: filter.Username, Type: filter.Type, Status: filter.Status, To: filter.To},
		"to":       {Username: filter.Username, Type: filter.Type, Status: filter.Status, From: filter.From},
		"model":    {Username: filter.Username, Type: filter.Type, Status: filter.Status, From: filter.From, To: filter.To, ModelID: "Vendor/Model"},
	} {
		if _, err := page(adminToken, 20, adminCursorScope(changed)); !errors.Is(err, ErrInvalid) {
			t.Errorf("changed admin %s accepted cursor: %v", name, err)
		}
	}
	if _, err := page(adminToken, 20, userScope); !errors.Is(err, ErrInvalid) {
		t.Errorf("user domain accepted admin cursor: %v", err)
	}
	model := filter
	model.ModelID = "Vendor/Model"
	modelToken := encodeCursor(stamp, id, adminCursorScope(model))
	if _, err := page(modelToken, 20, adminCursorScope(model)); err != nil {
		t.Fatalf("same model cursor rejected: %v", err)
	}
	for _, id := range []string{"vendor/Model", "Vendor/Model-v2", ""} {
		model.ModelID = id
		if _, err := page(modelToken, 20, adminCursorScope(model)); !errors.Is(err, ErrInvalid) {
			t.Errorf("changed model %q accepted cursor: %v", id, err)
		}
	}
}

func TestKeysetAnchorUnderInsertAndDelete(t *testing.T) {
	scope := userCursorScope(owner, UserFilter{})
	type row struct {
		created time.Time
		id      string
	}
	base := time.Date(2026, 12, 15, 8, 30, 0, 0, time.UTC)
	makeRow := func(n int, stamp time.Time) row {
		return row{stamp, fmt.Sprintf("00000000-0000-0000-0000-%012x", n)}
	}
	rows := []row{makeRow(5, base), makeRow(4, base), makeRow(3, base), makeRow(2, base.Add(-time.Minute)), makeRow(1, base.Add(-time.Minute))}
	query := func(cursor string, limit int) ([]row, string) {
		t.Helper()
		anchor, err := page(cursor, limit, scope)
		if err != nil {
			t.Fatal(err)
		}
		ordered := append([]row(nil), rows...)
		sort.Slice(ordered, func(i, j int) bool {
			if ordered[i].created.Equal(ordered[j].created) {
				return ordered[i].id > ordered[j].id
			}
			return ordered[i].created.After(ordered[j].created)
		})
		var matching []row
		for _, r := range ordered {
			if anchor == nil || r.created.Before(anchor.createdAt) || r.created.Equal(anchor.createdAt) && r.id < anchor.id {
				matching = append(matching, r)
			}
		}
		if len(matching) <= limit {
			return matching, ""
		}
		last := matching[limit-1]
		return matching[:limit], encodeCursor(last.created, last.id, scope)
	}
	first, next := query("", 2)
	if first[0].id != makeRow(5, base).id || first[1].id != makeRow(4, base).id || next != encodeCursor(base, first[1].id, scope) {
		t.Fatalf("wrong first page/visible anchor: %+v, %q", first, next)
	}
	rows = append(rows, makeRow(6, base.Add(time.Minute))) // inserted ahead of anchor
	rows = append(rows[:1], rows[2:]...)                   // delete the visible anchor row
	second, next := query(next, 2)
	if second[0].id != makeRow(3, base).id || second[1].id != makeRow(2, base).id || next != encodeCursor(base.Add(-time.Minute), second[1].id, scope) {
		t.Fatalf("duplicate/skip after insert/delete: %+v, %q", second, next)
	}
	third, next := query(next, 2)
	if len(third) != 1 || third[0].id != makeRow(1, base).id || next != "" {
		t.Fatalf("last page: %+v, %q", third, next)
	}
}

func TestListSQLKeysetPredicates(t *testing.T) {
	for _, tc := range []struct{ sql, ownerOrFilter, cursor string }{
		{userListSQL, "j.user_id=$1::uuid", "(j.created_at,j.id)<($4::timestamptz,$5::uuid)"},
		{adminListSQL, "u.account_normalized=lower($1)", "(j.created_at,j.id)<($9::timestamptz,$10::uuid)"},
	} {
		for _, required := range []string{tc.ownerOrFilter, tc.cursor, "ORDER BY j.created_at DESC,j.id DESC", "LIMIT"} {
			if !strings.Contains(tc.sql, required) {
				t.Errorf("missing %q in %s", required, tc.sql)
			}
		}
		if strings.Contains(tc.sql, "OFFSET") {
			t.Errorf("offset remains: %s", tc.sql)
		}
	}
}

type mockReadRow []any

func (r mockReadRow) Scan(dest ...any) error {
	if len(dest) != len(r) {
		return fmt.Errorf("scan destinations: got %d, want %d", len(dest), len(r))
	}
	for i := range dest {
		reflect.ValueOf(dest[i]).Elem().Set(reflect.ValueOf(r[i]))
	}
	return nil
}

type mockReadRows struct {
	pgx.Rows
	values    []mockReadRow
	index     int
	closed    bool
	scanError error
	rowsError error
}

func (r *mockReadRows) Next() bool { return r.index < len(r.values) }
func (r *mockReadRows) Scan(dest ...any) error {
	if r.scanError != nil {
		return r.scanError
	}
	err := r.values[r.index].Scan(dest...)
	r.index++
	return err
}
func (r *mockReadRows) Err() error { return r.rowsError }
func (r *mockReadRows) Close()     { r.closed = true }

type mockQueryer struct {
	query       string
	args        []any
	rows        *mockReadRows
	detail      mockReadRow
	rowError    error
	calls       int
	countQuery  string
	countArgs   []any
	countRows   []mockReadRow
	detailQuery string
	detailArgs  []any
}

func (q *mockQueryer) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.calls++
	if sql == userStatusCountsSQL || sql == userKeyStatusCountsSQL || sql == adminStatusCountsSQL || sql == adminBillingStatusCountsSQL {
		q.countQuery, q.countArgs = sql, args
		return &mockReadRows{values: q.countRows}, nil
	}
	q.query, q.args = sql, args
	if (sql == userListSQL || sql == userKeyListSQL) && q.rows != nil {
		// Existing list fixtures have no recorded media settings.
		for i, row := range q.rows.values {
			if len(row) == 19 {
				q.rows.values[i] = append(append(mockReadRow{}, row...), "", "", "", "", "")
			}
		}
	}
	return q.rows, nil
}
func (q *mockQueryer) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	q.calls++
	q.detailQuery, q.detailArgs = sql, args
	if sql != userGenerationSummarySQL {
		q.query, q.args = sql, args
	}
	if q.rowError != nil {
		return mockErrorRow{q.rowError}
	}
	return q.detail
}

type mockErrorRow struct{ err error }

func (r mockErrorRow) Scan(...any) error { return r.err }

func TestInjectedReaderRunsProductionProjections(t *testing.T) {
	pool := &pgxpool.Pool{} // guard only; a query on it would fail the test
	stamp := time.Date(2026, 12, 15, 8, 30, 12, 0, time.UTC)
	id1, id2 := "00000000-0000-0000-0000-000000000010", "00000000-0000-0000-0000-000000000009"
	zero, two := "0", "2"
	const oldName = "A.I.Cost 示例模型"
	pending := mockReadRow{id2, "image_edit", oldName, "settlement_pending", "0", stamp.Add(-time.Second), stamp, true, (*string)(nil), "1", &two, "0.000000", "demo-edit", "https://invalid.example/a.png", "available", &stamp, []byte(nil), "delivered", "pending"}
	q := &mockQueryer{rows: &mockReadRows{values: []mockReadRow{
		{id1, "image_generation", "model", "succeeded", "0", stamp, stamp, true, &zero, "0", &zero, "0.000000", id1, "openai", "available", &stamp, []byte(nil), "delivered", "settled"},
		pending,
	}}}
	s := NewWithQueryer(pool, q)
	if !s.Available() {
		t.Fatal("HTTP availability guard changed")
	}
	f := UserFilter{Type: "image"}
	user, err := s.UserList(context.Background(), owner, f, "", 1)
	if err != nil || len(user.Items) != 1 || user.Items[0].Type != "image" || !user.Items[0].DownloadAvailable || user.NextCursor != encodeCursor(stamp, id1, userCursorScope(owner, f)) {
		t.Fatalf("production user list: %+v, %v", user, err)
	}
	if q.query != userListSQL || !reflect.DeepEqual(q.args, []any{owner, "image", false, (*time.Time)(nil), (*string)(nil), 2, ""}) || !q.rows.closed {
		t.Fatalf("user SQL/args/close: %q, %#v, closed=%v", q.query, q.args, q.rows.closed)
	}
	if charge := user.Items[0].ActualChargedPoints; charge == nil || *charge != "0" {
		t.Fatalf("settled zero charge: %+v", user.Items[0])
	}
	if user.Items[0].OfferingID != id1 || user.Items[0].ModelID != "" || user.Items[0].Icon != "openai" {
		t.Fatal("incorrect internal offering or premature public name")
	}
	q.rows = &mockReadRows{values: []mockReadRow{pending}}
	second, err := s.UserList(context.Background(), owner, f, user.NextCursor, 1)
	if err != nil || len(second.Items) != 1 || second.Items[0].Type != "image" || second.NextCursor != "" {
		t.Fatalf("anchored production list: %+v, %v", second, err)
	}
	if second.Items[0].Icon != "" {
		t.Fatal("unapproved remote icon exposed")
	}
	if a, ok := q.args[3].(*time.Time); !ok || !a.Equal(stamp) {
		t.Fatalf("missing timestamp anchor: %#v", q.args[3])
	}
	if a, ok := q.args[4].(*string); !ok || *a != id1 {
		t.Fatalf("missing UUID anchor: %#v", q.args[4])
	}
	beforeScoped := q.calls
	for _, candidate := range []struct{ owner, kind string }{{"00000000-0000-0000-0000-000000000002", "image"}, {owner, "video"}} {
		if _, err := s.UserList(context.Background(), candidate.owner, UserFilter{Type: candidate.kind}, user.NextCursor, 1); !errors.Is(err, ErrInvalid) {
			t.Fatalf("cross-user/filter cursor accepted: %v", err)
		}
	}
	if _, err := s.AdminList(context.Background(), AdminFilter{}, user.NextCursor, 1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("user cursor accepted by admin: %v", err)
	}
	if q.calls != beforeScoped {
		t.Fatalf("scope mismatch reached queryer: %d -> %d", beforeScoped, q.calls)
	}
	q.detail = append(append(mockReadRow{}, pending...), "", "", "", "", "", "", "1024x1024", "", "", "", "", "", "", "", "", "", "", "1024", "1024", "")
	q.detail = append(q.detail, []byte(`{"capabilities":[{"id":"image_edit","parameters":[{"name":"size","label":"尺寸","type":"enum","options":["1024x1024"]}]}]}`), []byte(`{"size":"1024x1024"}`))
	detail, err := s.UserDetail(context.Background(), owner, id2)
	if err != nil || detail.ID != id2 || detail.Type != "image" || q.query != userDetailSQL || !reflect.DeepEqual(q.args, []any{id2, owner}) {
		t.Fatalf("production detail: %+v, %v, %q, %#v", detail, err, q.query, q.args)
	}
	if detail.Details == nil || len(detail.Details.Parameters) != 1 || detail.Details.Parameters[0].Value != "1024x1024" || detail.Details.ImageSize == nil || detail.Details.ImageSize.Width != 1024 {
		t.Fatalf("missing image dimensions: %+v", detail.Details)
	}
	for _, task := range []Generation{second.Items[0], detail} {
		if task.Model != "平台模型" || task.ActualChargedPoints != nil || task.ReservedPoints != "1" || task.DuePoints == nil || *task.DuePoints != "2" {
			t.Fatalf("pending settlement and hold: %+v", task)
		}
	}
	text := mockReadRow{id2, "text", "model", "succeeded", "2", stamp, stamp, false, &two, "0", &two, "1.000000", "demo-text", "", "", (*time.Time)(nil), []byte(nil), "delivered", "settled"}
	q.detail = append(append(mockReadRow{}, text...), "", "", "2", "0", "3", "4", "", "", "", "", "", "", "", "", "", "", "", "", "", "")
	q.detail = append(q.detail, []byte("{}"), []byte("{}"))
	detail, err = s.UserDetail(context.Background(), owner, id2)
	if err != nil || detail.Type != "text" || detail.DownloadAvailable || detail.ActualChargedPoints == nil || detail.RefundedPoints != "1.000000" ||
		!strings.Contains(q.query, "j.capability IN ('text',") || !strings.Contains(q.query, "j.capability <> 'text'") {
		t.Fatalf("text status and billing without media content: %+v, %v", detail, err)
	}
	if detail.Details == nil || *detail.Details.InputTokens != 9 || *detail.Details.OutputTokens != 0 {
		t.Fatalf("missing historical token evidence: %+v", detail.Details)
	}
	key := "00000000-0000-0000-0000-000000000099"
	q.detail = text
	detail, err = s.KeyDetail(context.Background(), owner, key, id2)
	if err != nil || detail.Type != "text" || q.query != keyDetailSQL || !strings.Contains(q.query, "j.api_key_id=$3::uuid") ||
		!reflect.DeepEqual(q.args, []any{id2, owner, key}) {
		t.Fatalf("key detail is not bound to owner and key: %+v, %v, %#v", detail, err, q.args)
	}
	q.rowError = pgx.ErrNoRows
	if _, err := s.KeyDetail(context.Background(), owner, key, id2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unmatched key must hide job existence: %v", err)
	}
	if _, err := s.UserDetail(context.Background(), owner, id2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing detail must hide existence: %v", err)
	}
	upstreamCharge := "0.00000001"
	settledAdmin := mockReadRow{id1, "account", "video_generation", oldName, "succeeded", "2", stamp, &two, "0", &two, "1.000000", true, &upstreamCharge, &zero, &upstreamCharge, id1, "wan", "kling-video", "", "delivered", "settled", "", "settled"}
	pendingAdmin := mockReadRow{id2, "account", "text", "gpt-6.2-sol", "settlement_pending", "0", stamp.Add(-time.Second), (*string)(nil), "1", &two, "0.000000", false, (*string)(nil), (*string)(nil), (*string)(nil), id2, "", "gpt-6.2-sol-private-route", "", "delivered", "pending", "", "awaiting_accounting"}
	q.rows = &mockReadRows{values: []mockReadRow{settledAdmin}}
	admin, err := s.AdminList(context.Background(), AdminFilter{Username: "account"}, "", 1)
	if err != nil || len(admin.Items) != 1 || admin.Items[0].Type != "video" || admin.Items[0].ModelID != id1 || q.query != adminListSQL || len(q.args) != 13 || q.args[0] != "account" || q.args[7] != 2 || !q.rows.closed {
		t.Fatalf("production admin list: %+v, %v, %q, %#v", admin, err, q.query, q.args)
	}
	if item := admin.Items[0]; item.Model != oldName || !item.Refundable || item.RefundedPoints != "1.000000" || item.UpstreamConsumeRaw == nil || *item.UpstreamConsumeRaw != upstreamCharge || item.UpstreamRefundRaw == nil || *item.UpstreamRefundRaw != "0" || item.UpstreamNetUSD == nil || *item.UpstreamNetUSD != upstreamCharge {
		t.Fatalf("recorded upstream amounts: %+v", item)
	}
	q.rows = &mockReadRows{values: []mockReadRow{settledAdmin, pendingAdmin}}
	admin, err = s.AdminList(context.Background(), AdminFilter{Username: "account"}, "", 1)
	if err != nil || admin.NextCursor != encodeCursor(stamp, id1, adminCursorScope(AdminFilter{Username: "account"})) {
		t.Fatalf("admin visible-row cursor: %+v, %v", admin, err)
	}
	q.rows = &mockReadRows{values: []mockReadRow{pendingAdmin}}
	adminNext, err := s.AdminList(context.Background(), AdminFilter{Username: "ACCOUNT"}, admin.NextCursor, 1)
	if err != nil || len(adminNext.Items) != 1 || adminNext.NextCursor != "" {
		t.Fatalf("normalized admin cursor roundtrip: %+v, %v", adminNext, err)
	}
	if item := adminNext.Items[0]; item.UpstreamConsumeRaw != nil || item.UpstreamRefundRaw != nil || item.UpstreamNetUSD != nil {
		t.Fatalf("unavailable upstream amounts: %+v", item)
	}
	if admin.Items[0].Icon != "wan" || adminNext.Items[0].Icon != "openai" {
		t.Fatalf("task icons must preserve explicit metadata and fall back for opaque model IDs: %q, %q", admin.Items[0].Icon, adminNext.Items[0].Icon)
	}
	if a, ok := q.args[8].(*time.Time); !ok || !a.Equal(stamp) {
		t.Fatalf("admin timestamp anchor absent: %#v", q.args[8])
	}
	if a, ok := q.args[9].(*string); !ok || *a != id1 {
		t.Fatalf("admin UUID anchor absent: %#v", q.args[9])
	}
	beforeAdminScope := q.calls
	if _, err := s.AdminList(context.Background(), AdminFilter{Username: "account", Type: "video"}, admin.NextCursor, 1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("changed admin filter accepted cursor: %v", err)
	}
	if _, err := s.UserList(context.Background(), owner, UserFilter{}, admin.NextCursor, 1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("admin cursor accepted by user: %v", err)
	}
	if q.calls != beforeAdminScope {
		t.Fatalf("admin scope mismatch reached queryer: %d -> %d", beforeAdminScope, q.calls)
	}
	before := q.calls
	for _, read := range []func() error{
		func() error {
			_, err := s.UserList(context.Background(), owner, UserFilter{}, "not-a-cursor", 1)
			return err
		},
		func() error {
			_, err := s.AdminList(context.Background(), AdminFilter{}, "not-a-cursor", 1)
			return err
		},
		func() error {
			_, err := NewWithQueryer(nil, q).UserDetail(context.Background(), owner, id1)
			return err
		},
		func() error {
			_, err := NewWithQueryer(pool, nil).UserDetail(context.Background(), owner, id1)
			return err
		},
		func() error {
			var typedNil *mockQueryer
			_, err := NewWithQueryer(pool, typedNil).UserDetail(context.Background(), owner, id1)
			return err
		},
	} {
		if err := read(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid reader request: %v", err)
		}
	}
	if q.calls != before {
		t.Fatalf("invalid request reached queryer: %d -> %d", before, q.calls)
	}
}

func TestJobsNilAndTypedNilServiceFailClosed(t *testing.T) {
	var typedNil *Service
	for _, service := range []*Service{nil, {}, typedNil} {
		if service != nil && service.Available() {
			t.Fatal("unconfigured jobs service reports available")
		}
		if _, err := service.UserList(context.Background(), owner, UserFilter{}, "", 20); !errors.Is(err, ErrInvalid) {
			t.Fatalf("nil jobs service user list error = %v", err)
		}
		if _, err := service.UserDetail(context.Background(), owner, "00000000-0000-0000-0000-000000000002"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("nil jobs service detail error = %v", err)
		}
		if _, err := service.AdminList(context.Background(), AdminFilter{}, "", 20); !errors.Is(err, ErrInvalid) {
			t.Fatalf("nil jobs service admin list error = %v", err)
		}
	}
}

func TestRepositoryOwnerBoundsAdminFiltersAndScanClose(t *testing.T) {
	pool := &pgxpool.Pool{}
	stamp := time.Date(2026, 12, 15, 8, 30, 12, 0, time.UTC)
	id := "00000000-0000-0000-0000-000000000010"
	q := &mockQueryer{rows: &mockReadRows{values: []mockReadRow{{id, "video_generation", "model", "queued", "0", stamp, stamp, false, (*string)(nil), "0", (*string)(nil), "0.000000", "demo-video", "", "pending", (*time.Time)(nil), []byte(nil), "pending", "awaiting_evidence"}}}}
	s := NewWithQueryer(pool, q)
	if _, err := s.UserList(context.Background(), owner, UserFilter{Type: "video"}, "", 100); err != nil {
		t.Fatal(err)
	}
	if q.args[0] != owner || q.args[1] != "video" || q.args[5] != 101 {
		t.Fatalf("owner-bound bounded query: %#v", q.args)
	}
	before := q.calls
	for _, limit := range []int{0, 101} {
		if _, err := s.UserList(context.Background(), owner, UserFilter{}, "", limit); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted user limit %d: %v", limit, err)
		}
		if _, err := s.AdminList(context.Background(), AdminFilter{}, "", limit); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted admin limit %d: %v", limit, err)
		}
	}
	if q.calls != before {
		t.Fatal("invalid limits reached database")
	}
	from, to := stamp.Add(-time.Hour), stamp.Add(time.Hour)
	f := AdminFilter{Username: "Example_1", ModelID: "demo-edit", Type: "image", Status: "settlement_pending", From: &from, To: &to, SettlementStatus: "pending"}
	q.rows = &mockReadRows{values: []mockReadRow{{id, "Example_1", "image_edit", "model", "settlement_pending", "0", stamp, (*string)(nil), "1", (*string)(nil), "0.000000", false, (*string)(nil), (*string)(nil), (*string)(nil), "demo-edit", "", "unknown-edit", "", "delivered", "pending", "", "awaiting_accounting"}}}
	admin, err := s.AdminList(context.Background(), f, "", 100)
	if err != nil || len(admin.Items) != 1 || admin.Items[0].Type != "image" {
		t.Fatalf("admin projection: %+v, %v", admin, err)
	}
	if !strings.Contains(q.query, "n.call_name=$5") || !strings.Contains(q.query, "j.offering_id=NULLIF($6::text,'')::uuid") || !reflect.DeepEqual(q.args, []any{f.Username, f.Type, f.From, f.To, f.ModelID, f.OfferingID, f.Status, 101, (*time.Time)(nil), (*string)(nil), f.SettlementStatus, f.NeedsReview, f.TaskID}) {
		t.Fatalf("admin bound filters: %#v", q.args)
	}
	for _, tc := range []struct {
		name  string
		admin bool
	}{{"user", false}, {"admin", true}} {
		t.Run(tc.name, func(t *testing.T) {
			failure := errors.New("scan failed")
			q.rows = &mockReadRows{values: []mockReadRow{{}}, scanError: failure}
			if tc.admin {
				_, err = s.AdminList(context.Background(), f, "", 1)
			} else {
				_, err = s.UserList(context.Background(), owner, UserFilter{}, "", 1)
			}
			if !errors.Is(err, failure) || !q.rows.closed {
				t.Fatalf("scan error not propagated or rows not closed: %v, closed=%v", err, q.rows.closed)
			}
		})
	}
}
