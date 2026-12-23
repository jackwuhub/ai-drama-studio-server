package apikey

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSecretEntropyAndDigest(t *testing.T) {
	a, err := newSecret()
	if err != nil {
		t.Fatal(err)
	}
	b, err := newSecret()
	if err != nil {
		t.Fatal(err)
	}
	if a == b || !strings.HasPrefix(a, "sk-") || !strings.HasPrefix(b, "sk-") || !validSecret(a) || !validSecret(b) {
		t.Fatal("generated secrets are not distinct valid credentials")
	}
	if !validSecret("ads_sk_" + strings.TrimPrefix(a, "sk-")) {
		t.Fatal("legacy platform Key rejected")
	}
	if hash(a) != sha256.Sum256([]byte(a)) {
		t.Fatal("digest differs from SHA-256")
	}
	for _, invalid := range []string{"", "ads_sk_short", a + "!", a[:10] + " " + a[11:]} {
		if validSecret(invalid) {
			t.Fatal("accepted malformed credential")
		}
	}
}

func TestCreateValidation(t *testing.T) {
	now := time.Now()
	id := "00000000-0000-4000-8000-000000000001"
	base := CreateInput{Alias: "desktop", AllowedOfferingIDs: []string{id}, PointsLimit: "0.000001"}
	if limit, err := validateCreate(base, now); err != nil || limit == nil || *limit != "0.000001" {
		t.Fatalf("finite limit: %v, %v", limit, err)
	}
	base.PointsLimit = ""
	if limit, err := validateCreate(base, now); err != nil || limit != nil {
		t.Fatalf("empty limit must be unlimited: %v, %v", limit, err)
	}
	for _, ids := range [][]string{nil, {}} {
		if _, err := validateCreate(CreateInput{Alias: "desktop", AllowedOfferingIDs: ids}, now); err != nil || modelAccessMode(ids) != ModelAccessAll {
			t.Fatalf("empty selection must default to all: %v", err)
		}
	}
	cases := []CreateInput{
		{Alias: "", AllowedOfferingIDs: []string{id}, PointsLimit: "1"},
		{Alias: " desktop", AllowedOfferingIDs: []string{id}, PointsLimit: "1"},
		{Alias: "desktop", AllowedOfferingIDs: []string{id, id}, PointsLimit: "1"},
		{Alias: "desktop", AllowedOfferingIDs: []string{id, id}},
		{Alias: "desktop", AllowedOfferingIDs: []string{"invalid"}, PointsLimit: "1"},
		{Alias: "desktop", AllowedOfferingIDs: []string{id}, PointsLimit: "0"},
		{Alias: "desktop", AllowedOfferingIDs: []string{id}, PointsLimit: "0.0000001"},
		{Alias: "desktop", AllowedOfferingIDs: []string{id}, PointsLimit: "1", ExpiresAt: &now},
	}
	for _, in := range cases {
		if _, err := validateCreate(in, now); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected invalid request for %#v", in)
		}
	}
}

func TestUUID(t *testing.T) {
	id, err := newUUID()
	if err != nil || !validUUID(id) {
		t.Fatal("invalid generated UUID", err)
	}
	if validUUID("00000000-0000-0000-0000-00000000000z") {
		t.Fatal("accepted invalid UUID")
	}
}

const (
	jobOwner    = "00000000-0000-4000-8000-000000000001"
	jobOther    = "00000000-0000-4000-8000-000000000002"
	jobKey      = "00000000-0000-4000-8000-000000000003"
	jobOtherKey = "00000000-0000-4000-8000-000000000004"
	jobID       = "00000000-0000-4000-8000-000000000005"
)

func TestJobSummarySQLOnlyExposesScopedPublicFields(t *testing.T) {
	for _, condition := range []string{"WHERE j.user_id=$1::uuid AND j.api_key_id=$2::uuid", "(j.created_at,j.id)<($3::timestamptz,$4::uuid)", "ORDER BY j.created_at DESC,j.id DESC LIMIT $5", "j.offering_id::text", "settled_ledger_effective_points')::numeric,j.charged_points)::text", "j.refunded_points::text"} {
		if !strings.Contains(jobSummariesSQL, condition) {
			t.Fatalf("missing SQL clause %q", condition)
		}
	}
	if !strings.Contains(jobSummariesOwnerSQL, "user_id=$1::uuid AND id=$2::uuid") {
		t.Fatal("owner check must be scoped to owner and key")
	}
	for _, forbidden := range []string{"SELECT *", "public_input_summary", "validated_parameters", "result_reference", "upstream_", "prompt", "skill", "display_name", "quoted_points"} {
		if strings.Contains(strings.ToLower(jobSummariesSQL), forbidden) {
			t.Fatalf("sensitive SQL projection: %q", forbidden)
		}
	}
	for _, forbidden := range []string{"k.status", "status='active'", "expires_at"} {
		if strings.Contains(jobSummariesOwnerSQL, forbidden) {
			t.Fatalf("historical keys should remain queryable: %q", forbidden)
		}
	}
}

func TestJobSummaryCursorBindingAndCanonicalEncoding(t *testing.T) {
	timestamp := time.Date(2026, 12, 10, 8, 9, 10, 123456789, time.UTC)
	cursor := encodeJobSummaryCursor(jobOwner, jobKey, timestamp, jobID)
	created, id, err := decodeJobSummaryCursor(cursor, jobOwner, jobKey)
	if err != nil || !created.Equal(timestamp) || *id != jobID {
		t.Fatalf("cursor failed to round trip: %v", err)
	}
	if strings.Contains(cursor, jobOwner) || strings.Contains(cursor, jobKey) {
		t.Fatal("cursor exposes scope")
	}
	for _, test := range []struct{ value, owner, key string }{
		{cursor, jobOther, jobKey}, {cursor, jobOwner, jobOtherKey},
		{"not base64!", jobOwner, jobKey},
		{base64.RawURLEncoding.EncodeToString([]byte("v1|" + jobSummaryScope(jobOwner, jobKey) + "|" + timestamp.Format(time.RFC3339Nano) + "|" + jobID)), jobOwner, jobKey},
		{base64.RawURLEncoding.EncodeToString([]byte("v2|" + jobSummaryScope(jobOwner, jobKey) + "|2026-12-10T16:09:10+08:00|" + jobID)), jobOwner, jobKey},
		{cursor + "=", jobOwner, jobKey},
	} {
		if _, _, err := decodeJobSummaryCursor(test.value, test.owner, test.key); !errors.Is(err, ErrInvalid) {
			t.Fatalf("unexpectedly accepted malformed/cross-scope cursor: %s, %v", test.value, err)
		}
	}
	created, id, err = decodeJobSummaryCursor("", jobOwner, jobKey)
	if err != nil || created != nil || id != nil {
		t.Fatalf("empty cursor should select first page: %v", err)
	}
}

type testJobSummaryRow struct{ exists bool }

func (r testJobSummaryRow) Scan(dest ...any) error {
	*dest[0].(*bool) = r.exists
	return nil
}

type testJobSummaryDB struct {
	exists bool
	calls  int
}

func (d *testJobSummaryDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	d.calls++
	if sql != jobSummariesOwnerSQL || len(args) != 2 || args[0] != jobOwner || args[1] != jobKey {
		panic("ownership query must filter owner and key")
	}
	return testJobSummaryRow{exists: d.exists}
}

func TestJobSummaryOwnerNotFound(t *testing.T) {
	db := &testJobSummaryDB{}
	// Service maps repository ownership absence to ErrNotFound; the repository
	// itself returns only the ownership projection.
	if exists, err := (readRepository{q: ownerOnlyQueryer{db}}).checkJobSummaryOwner(context.Background(), jobOwner, jobKey); err != nil || exists || db.calls != 1 {
		t.Fatalf("unauthorized key must project false, got exists=%v err=%v", exists, err)
	}
	db.exists = true
	if exists, err := (readRepository{q: ownerOnlyQueryer{db}}).checkJobSummaryOwner(context.Background(), jobOwner, jobKey); err != nil || !exists {
		t.Fatalf("owned key rejected: exists=%v err=%v", exists, err)
	}
}

type ownerOnlyQueryer struct{ *testJobSummaryDB }

func (ownerOnlyQueryer) Query(context.Context, string, ...any) (pgx.Rows, error) {
	panic("owner-only queryer must not load jobs")
}

func TestJobSummariesNilDBFailsClosed(t *testing.T) {
	for _, service := range []*Service{nil, {}} {
		page, err := service.JobSummaries(context.Background(), jobOwner, jobKey, "", 20)
		if !errors.Is(err, ErrInvalid) || len(page.Items) != 0 || page.NextCursor != "" {
			t.Fatalf("nil DB must fail closed, got page=%+v err=%v", page, err)
		}
	}
}

type testJobSummaryRows struct {
	pgx.Rows
	remaining int
	closed    bool
}

func (r *testJobSummaryRows) Next() bool {
	if r.remaining == 0 {
		return false
	}
	r.remaining--
	return true
}

func (r *testJobSummaryRows) Scan(dest ...any) error {
	*dest[0].(*string) = jobID
	*dest[1].(*string) = jobID
	*dest[2].(*string) = "image"
	*dest[3].(*string) = "succeeded"
	*dest[4].(*time.Time) = time.Date(2026, 12, 10, 8, 9, 10, 0, time.UTC)
	*dest[5].(*string) = "1.000000"
	*dest[6].(*string) = "0.000000"
	return nil
}

func (r *testJobSummaryRows) Err() error { return nil }
func (r *testJobSummaryRows) Close()     { r.closed = true }

type testJobSummaryQueryer struct {
	ownerCalls int
	jobCalls   int
	rows       *testJobSummaryRows
	exists     bool
}

func (q *testJobSummaryQueryer) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	q.ownerCalls++
	if sql != jobSummariesOwnerSQL || len(args) != 2 || args[0] != jobOwner || args[1] != jobKey {
		panic("owner query must use production SQL and scope")
	}
	return testJobSummaryRow{exists: q.exists}
}

func (q *testJobSummaryQueryer) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.jobCalls++
	if sql != jobSummariesSQL || len(args) != 5 || args[0] != jobOwner || args[1] != jobKey || args[2] != (*time.Time)(nil) || args[3] != (*string)(nil) || args[4] != 2 {
		panic("jobs query must use production SQL, scope, and page limit")
	}
	return q.rows, nil
}

func TestJobSummariesInjectedQueryerUsesProductionReadPath(t *testing.T) {
	var _ Queryer = (pgx.Tx)(nil)
	var _ Queryer = (*pgxpool.Pool)(nil)
	rows := &testJobSummaryRows{remaining: 1}
	reader := &testJobSummaryQueryer{rows: rows, exists: true}
	service := NewWithJobQueryer(&pgxpool.Pool{}, reader)
	page, err := service.JobSummaries(context.Background(), jobOwner, jobKey, "", 1)
	if err != nil || reader.ownerCalls != 1 || reader.jobCalls != 1 || !rows.closed {
		t.Fatalf("production read path not exercised through injected queryer: page=%+v err=%v reader=%+v rows=%+v", page, err, reader, rows)
	}
	if len(page.Items) != 1 || page.Items[0].ID != jobID || page.Items[0].OfferingID != jobID || page.Items[0].PublicModelID != "" || page.NextCursor != "" {
		t.Fatalf("unexpected job metadata: %+v", page)
	}
	if normal := New(service.db).jobReader(); normal != service.db {
		t.Fatal("uninjected production service must use its DB pool")
	}
}

func TestJobSummariesInjectedReaderNilGuards(t *testing.T) {
	reader := &testJobSummaryQueryer{}
	var typedNil *testJobSummaryQueryer
	for _, test := range []struct {
		name    string
		service *Service
	}{
		{"missing DB with injected reader", NewWithJobQueryer(nil, reader)},
		{"nil reader", NewWithJobQueryer(&pgxpool.Pool{}, nil)},
		{"typed nil reader", NewWithJobQueryer(&pgxpool.Pool{}, typedNil)},
	} {
		t.Run(test.name, func(t *testing.T) {
			page, err := test.service.JobSummaries(context.Background(), jobOwner, jobKey, "", 1)
			if !errors.Is(err, ErrInvalid) || len(page.Items) != 0 || page.NextCursor != "" {
				t.Fatalf("nil dependency must fail closed: page=%+v err=%v", page, err)
			}
		})
	}
	if reader.ownerCalls != 0 || reader.jobCalls != 0 {
		t.Fatal("nil DB guard must reject before querying injected reader")
	}
}

func TestJobSummariesMissingOwnerDoesNotReadJobs(t *testing.T) {
	reader := &testJobSummaryQueryer{}
	service := NewWithJobQueryer(&pgxpool.Pool{}, reader)
	page, err := service.JobSummaries(context.Background(), jobOwner, jobKey, "", 1)
	if !errors.Is(err, ErrNotFound) || reader.ownerCalls != 1 || reader.jobCalls != 0 || len(page.Items) != 0 {
		t.Fatalf("missing owner must fail before query: page=%+v err=%v reader=%+v", page, err, reader)
	}
}

// readRows deliberately embeds pgx.Rows so unneeded interface methods panic;
// Scan fails if the read projection unexpectedly acquires another column.
type readRows struct {
	pgx.Rows
	values []any
	closed bool
	err    error
}

func (r *readRows) Next() bool {
	if len(r.values) == 0 {
		return false
	}
	return true
}

func (r *readRows) Scan(dest ...any) error {
	if len(dest) != len(r.values) {
		return errors.New("unexpected projection width")
	}
	for i, value := range r.values {
		switch p := dest[i].(type) {
		case *string:
			*p = value.(string)
		case **string:
			*p = value.(*string)
		case *int:
			*p = value.(int)
		case *int64:
			*p = value.(int64)
		case *time.Time:
			*p = value.(time.Time)
		case **time.Time:
			*p = value.(*time.Time)
		default:
			return errors.New("unexpected destination type")
		}
	}
	r.values = nil
	return nil
}

func (r *readRows) Err() error { return r.err }
func (r *readRows) Close()     { r.closed = true }

type readMock struct {
	querySQL string
	args     []any
	rows     *readRows
}

func (m *readMock) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	m.querySQL, m.args = sql, args
	return m.rows, nil
}

func (m *readMock) QueryRow(context.Context, string, ...any) pgx.Row {
	panic("unexpected owner read")
}

func TestReadRepositoryScopedProjectionAndClose(t *testing.T) {
	ctx := context.Background()
	start, end := time.Unix(0, 0), time.Unix(1, 0)
	now := time.Now().UTC()
	for _, test := range []struct {
		name string
		sql  string
		args []any
		data []any
		read func(readRepository) error
	}{
		{"list", listSQL, []any{jobOwner, start, end}, []any{jobKey, "alias", "ads_sk_", (*string)(nil), "1", "0", "active", (*time.Time)(nil), now, ModelAccessAllowlist, 1, "1"}, func(r readRepository) error {
			items, err := r.list(ctx, jobOwner, start, end)
			if err == nil && (len(items) != 1 || items[0].UserID != jobOwner || items[0].PointsLimit != nil || items[0].ConsumedThisMonth != "1" || items[0].ModelAccessMode != ModelAccessAllowlist) {
				return errors.New("list projection mismatch")
			}
			return err
		}},
		{"usage", usageSQL, []any{jobOwner, jobKey}, []any{jobID, int64(1), "2", "1"}, func(r readRepository) error {
			items, err := r.usage(ctx, jobOwner, jobKey)
			if err == nil && (len(items) != 1 || items[0].OfferingID != jobID || items[0].PublicModelID != "") {
				return errors.New("usage projection mismatch")
			}
			return err
		}},
		{"offerings", allowedOfferingsSQL, []any{jobKey, jobOwner}, []any{jobID}, func(r readRepository) error {
			items, err := r.allowedOfferings(ctx, jobOwner, jobKey)
			if err == nil && (len(items) != 1 || items[0] != jobID) {
				return errors.New("offering projection mismatch")
			}
			return err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			rows := &readRows{values: test.data}
			mock := &readMock{rows: rows}
			if err := test.read(readRepository{q: mock}); err != nil {
				t.Fatal(err)
			}
			if !rows.closed || mock.querySQL != test.sql || len(mock.args) != len(test.args) {
				t.Fatalf("read did not scope SQL or close rows: SQL=%q args=%v closed=%v", mock.querySQL, mock.args, rows.closed)
			}
			for i := range test.args {
				if mock.args[i] != test.args[i] {
					t.Fatalf("argument %d mismatch: %v", i, mock.args)
				}
			}
		})
	}
	for _, sql := range []string{listSQL, usageSQL, allowedOfferingsSQL, jobSummariesSQL} {
		projection := strings.SplitN(strings.ToLower(sql), " from ", 2)[0]
		for _, forbidden := range []string{"secret_hash", "prompt", "skill", "upstream_", "result_reference", "cost", "select *"} {
			if strings.Contains(projection, forbidden) {
				t.Fatalf("read projection leaks %s: %q", forbidden, sql)
			}
		}
	}
}

func TestReadRepositoryClosesRowsOnIterationError(t *testing.T) {
	want := errors.New("iteration failed")
	for _, test := range []struct {
		name string
		read func(readRepository) error
	}{
		{"list", func(r readRepository) error {
			_, err := r.list(context.Background(), jobOwner, time.Unix(0, 0), time.Unix(1, 0))
			return err
		}},
		{"usage", func(r readRepository) error {
			_, err := r.usage(context.Background(), jobOwner, jobKey)
			return err
		}},
		{"offerings", func(r readRepository) error {
			_, err := r.allowedOfferings(context.Background(), jobOwner, jobKey)
			return err
		}},
		{"jobs", func(r readRepository) error {
			_, err := r.jobSummaries(context.Background(), jobOwner, jobKey, nil, nil, 2)
			return err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			rows := &readRows{err: want}
			if err := test.read(readRepository{q: &readMock{rows: rows}}); !errors.Is(err, want) || !rows.closed {
				t.Fatalf("iteration error must propagate and close rows: err=%v closed=%v", err, rows.closed)
			}
		})
	}
}

type writeCall struct {
	sql  string
	args []any
	row  any
	rows int64
	err  error
}

type writeMock struct {
	t     *testing.T
	calls []writeCall
}

func (m *writeMock) next(sql string, args []any) writeCall {
	m.t.Helper()
	if len(m.calls) == 0 {
		m.t.Fatalf("unexpected write: %q", sql)
	}
	call := m.calls[0]
	m.calls = m.calls[1:]
	if sql != call.sql || !reflect.DeepEqual(args, call.args) {
		m.t.Fatalf("write SQL/arguments mismatch: got %q %#v, want %q %#v", sql, args, call.sql, call.args)
	}
	return call
}

type writeRow struct {
	value  any
	values []any
	err    error
}

func (r writeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(r.values) != 0 {
		if len(dest) != len(r.values) {
			return errors.New("wrong row projection")
		}
		for i, value := range r.values {
			switch p := dest[i].(type) {
			case *string:
				*p = value.(string)
			case **string:
				*p = value.(*string)
			case *time.Time:
				*p = value.(time.Time)
			case **time.Time:
				*p = value.(*time.Time)
			default:
				return errors.New("unexpected projection destination")
			}
		}
		return nil
	}
	if len(dest) != 1 {
		return errors.New("wrong row projection")
	}
	switch p := dest[0].(type) {
	case *string:
		*p = r.value.(string)
	case *int:
		*p = r.value.(int)
	case *bool:
		*p = r.value.(bool)
	case *time.Time:
		*p = r.value.(time.Time)
	default:
		return errors.New("unexpected scan destination")
	}
	return nil
}

func (m *writeMock) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	c := m.next(sql, args)
	if values, ok := c.row.([]any); ok {
		return writeRow{values: values, err: c.err}
	}
	return writeRow{value: c.row, err: c.err}
}

func (m *writeMock) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c := m.next(sql, args)
	return pgconn.NewCommandTag("UPDATE " + string(rune('0'+c.rows))), c.err
}

func TestWriteRepositoryCreateLockAndInsertOrder(t *testing.T) {
	ctx := context.Background()
	created := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	digest := hash("credential")
	limit := "5.000000"
	key := Key{ID: jobKey, UserID: jobOwner, Alias: "alias", Prefix: "ads_sk_prefix", PointsLimit: &limit, ModelAccessMode: ModelAccessAllowlist}
	m := &writeMock{t: t, calls: []writeCall{
		{sql: lockUserSQL, args: []any{jobOwner}, row: "active"},
		{sql: countKeysSQL, args: []any{jobOwner}, row: 3},
		{sql: insertKeySQL, args: []any{jobKey, jobOwner, "alias", "ads_sk_prefix", digest[:], &limit, (*time.Time)(nil), ModelAccessAllowlist}, row: created},
		{sql: insertKeySQL, args: []any{jobKey, jobOwner, "alias", "ads_sk_prefix", digest[:], (*string)(nil), (*time.Time)(nil), ModelAccessAll}, row: created},
		{sql: insertAllowedModelSQL, args: []any{jobKey, jobID}},
	}}
	r := writeRepository{q: m}
	status, err := r.lockUser(ctx, jobOwner)
	if err != nil || status != "active" {
		t.Fatalf("user lock: %q %v", status, err)
	}
	count, err := r.countKeys(ctx, jobOwner)
	if err != nil || count != 3 {
		t.Fatalf("key count: %d %v", count, err)
	}
	date, err := r.insertKey(ctx, key, digest)
	if err != nil || !date.Equal(created) {
		t.Fatalf("created date: %v %v", date, err)
	}
	key.PointsLimit = nil
	key.ModelAccessMode = ModelAccessAll
	if _, err := r.insertKey(ctx, key, digest); err != nil {
		t.Fatal(err)
	}
	if err := r.insertAllowedModel(ctx, jobKey, jobID); err != nil {
		t.Fatal(err)
	}
	if len(m.calls) != 0 {
		t.Fatal("write sequence incomplete")
	}
}

func TestWriteRepositoryAuthenticateDigestAndLastUsed(t *testing.T) {
	ctx := context.Background()
	created := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	digest := hash("credential")
	m := &writeMock{t: t, calls: []writeCall{
		{sql: authenticateSQL, args: []any{digest[:]}, row: []any{jobKey, jobOwner, "alias", "ads_sk_prefix", (*string)(nil), "1.000000", "2.000000", "active", (*time.Time)(nil), created, ModelAccessAll}},
		{sql: updateLastUsedSQL, args: []any{jobKey}, rows: 1},
	}}
	r := writeRepository{q: m}
	k, err := r.authenticate(ctx, digest)
	if err != nil || k.ID != jobKey || k.UserID != jobOwner || k.PointsLimit != nil || k.ReservedPoints != "2.000000" || !k.CreatedAt.Equal(created) {
		t.Fatalf("digest projection: key=%+v err=%v", k, err)
	}
	if err := r.updateLastUsed(ctx, k.ID); err != nil || len(m.calls) != 0 {
		t.Fatalf("last-used update: %v remaining=%d", err, len(m.calls))
	}
}

func TestWriteRepositoryConditionalSQLAndRows(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	m := &writeMock{t: t, calls: []writeCall{
		{sql: "SELECT to_regclass('public.model_activation_contracts') IS NOT NULL\n\tAND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=18)", row: false},
		{sql: authorizeModelSQL, args: []any{now, jobKey, jobOwner, jobID}, row: false},
		{sql: statusTransitionSQL, args: []any{jobOwner, jobKey, "paused", "active"}, rows: 0},
		{sql: softDeleteSQL, args: []any{jobOwner, jobKey}, rows: 1},
		{sql: `SELECT status FROM public.api_keys WHERE id=$1 AND user_id=$2 FOR UPDATE`, args: []any{jobKey, jobOwner}, row: "active"},
		{sql: "SELECT to_regclass('public.model_activation_contracts') IS NOT NULL\n\tAND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=18)", row: false},
		{sql: reserveSQL, args: []any{now, jobKey, jobOwner, jobID, "2.000000"}, rows: 1},
		{sql: settleSQL, args: []any{jobKey, jobOwner, "2.000000", "1.000000"}, rows: 1},
		{sql: releaseSQL, args: []any{jobKey, jobOwner, "2.000000"}, rows: 0},
	}}
	r := writeRepository{q: m}
	allowed, err := r.authorizeModel(ctx, now, jobKey, jobOwner, jobID)
	if err != nil || allowed {
		t.Fatalf("authorization: %v %v", allowed, err)
	}
	rows, err := r.setStatus(ctx, jobOwner, jobKey, "active", "paused")
	if err != nil || rows != 0 {
		t.Fatalf("status: %d %v", rows, err)
	}
	rows, err = r.softDelete(ctx, jobOwner, jobKey)
	if err != nil || rows != 1 {
		t.Fatalf("soft delete: %d %v", rows, err)
	}
	rows, err = r.reserve(ctx, now, jobKey, jobOwner, jobID, "2.000000")
	if err != nil || rows != 1 {
		t.Fatalf("reserve: %d %v", rows, err)
	}
	rows, err = r.settle(ctx, jobKey, jobOwner, "2.000000", "1.000000")
	if err != nil || rows != 1 {
		t.Fatalf("settle: %d %v", rows, err)
	}
	rows, err = r.release(ctx, jobKey, jobOwner, "2.000000")
	if err != nil || rows != 0 || len(m.calls) != 0 {
		t.Fatalf("release: %d %v remaining=%d", rows, err, len(m.calls))
	}
	for _, clause := range []string{"WITH eligible(id) AS (", "k.points_limit IS NULL OR k.consumed_points+k.reserved_points+$5::numeric<=k.points_limit", "EXISTS(SELECT 1 FROM eligible e WHERE e.id=$4::uuid::text)", ModelAccessPredicateSQL("$4::uuid")} {
		if !strings.Contains(reserveSQL, clause) {
			t.Fatalf("reserve lost atomic eligibility/limit clause %q", clause)
		}
	}
}

func TestWriteRepositoryNilQueryer(t *testing.T) {
	var typedNil *writeMock
	if !nilWriteQueryer(nil) || !nilWriteQueryer(typedNil) || nilWriteQueryer(&writeMock{}) {
		t.Fatal("nil/typed nil queryer guard")
	}
}

func TestSoftDeleteKeepsOwnerScopedHistoryAndAccounting(t *testing.T) {
	for _, clause := range []string{"UPDATE api_keys SET", "status='revoked'", "revoked_at=clock_timestamp()", "user_id=$1 AND id=$2"} {
		if !strings.Contains(softDeleteSQL, clause) {
			t.Fatalf("soft delete missing %q", clause)
		}
	}
	for _, query := range []string{listSQL, usageOwnerSQL, jobSummariesOwnerSQL, settleSQL, releaseSQL} {
		if strings.Contains(query, "'active'") || strings.Contains(query, "'revoked'") {
			t.Fatalf("soft deletion must not filter history or in-flight accounting: %s", query)
		}
	}
	if !strings.Contains(countKeysSQL, "status <> 'revoked'") || !strings.Contains(reserveSQL, "k.status='active'") {
		t.Fatal("deleted Key must free a slot and reject new reservations")
	}
}
