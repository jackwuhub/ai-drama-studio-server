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

func TestPublicCallNamesByOfferingUsesOnlyStoredPrimaryBindings(t *testing.T) {
	const retired = "00000000-0000-4000-8000-000000000002"
	const uuidShapedRegisteredName = "00000000-0000-4000-8000-000000000003"
	const uppercase = "ABC00000-0000-4000-8000-000000000001"
	wanted := strings.ToLower(uppercase)
	rows := &publishedReviewRows{values: [][]any{{wanted, uuidShapedRegisteredName}}}
	db := &publishedReviewDB{row: publishedReviewRow{value: true}, rows: rows}
	store := PublicStore{repo: readRepository{db: db}}
	ids := []string{uppercase, retired}
	names, err := store.PublicCallNamesByOffering(t.Context(), ids)
	if err != nil || !reflect.DeepEqual(names, map[string]string{uppercase: uuidShapedRegisteredName}) {
		t.Fatalf("primary names = %v, %v; retired offering must not inherit a reused name", names, err)
	}
	if db.rowSQL != offeringCallNamesAvailableSQL || db.querySQL != offeringCallNamesSQL ||
		!strings.Contains(db.querySQL, "AND is_primary") || strings.Contains(db.querySQL, "model_id") ||
		!reflect.DeepEqual(db.queryArgs, []any{[]string{wanted, retired}}) || !rows.closed {
		t.Fatalf("unexpected name query %q with %v (closed=%t)", db.querySQL, db.queryArgs, rows.closed)
	}
	if _, err = store.PublicCallNamesByOffering(t.Context(), []string{"not-an-offering"}); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("invalid offering must not be passed to a UUID cast: %v", err)
	}
}

func TestPublicCallNamesByOfferingLegacyFallbackDoesNotEchoOpaqueIDs(t *testing.T) {
	const noAlias = "00000000-0000-4000-8000-000000000002"
	const legacyUUID = "00000000-0000-4000-8000-000000000003"
	db := &publishedReviewDB{row: publishedReviewRow{}, rows: &publishedReviewRows{values: [][]any{
		{reviewedOfferingUUID, "old-readable-name"}, {noAlias, "mdl-0123456789abcdef0123456789abcdef"}, {legacyUUID, legacyUUID},
	}}}
	store := PublicStore{repo: readRepository{db: db}}
	names, err := store.PublicCallNamesByOffering(t.Context(), []string{reviewedOfferingUUID, noAlias, legacyUUID})
	if err != nil || !reflect.DeepEqual(names, map[string]string{reviewedOfferingUUID: "old-readable-name"}) || db.querySQL != preCallNamesOfferingSQL {
		t.Fatalf("legacy projection=%v err=%v sql=%q", names, err, db.querySQL)
	}
}

type exactOfferingNameDB struct {
	publishedReviewDB
	offering    string
	lookupErr   error
	nameLookups int
}

func (d *exactOfferingNameDB) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	if query != offeringIDByCallNameSQL {
		return d.publishedReviewDB.QueryRow(ctx, query, args...)
	}
	d.rowSQL, d.rowArgs = query, args
	d.nameLookups++
	return offeringNameRow{d.offering, d.lookupErr}
}

type offeringNameRow struct {
	value string
	err   error
}

type acceptedModelFixture struct {
	publishedReviewDB
	registered, legacy, scope string
}

func (d *acceptedModelFixture) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	if query != acceptedModelSQL {
		return d.publishedReviewDB.QueryRow(ctx, query, args...)
	}
	d.rowSQL, d.rowArgs = query, args
	if args[0] != d.registered {
		return offeringNameRow{err: pgx.ErrNoRows}
	}
	scope := d.scope
	if scope == "" {
		scope = AICostPrimaryScope
	}
	return acceptedModelFixtureRow{[]string{reviewedOfferingUUID, d.legacy, d.registered, "火山-超分-720p", scope}}
}

type acceptedModelFixtureRow struct{ values []string }

func (r acceptedModelFixtureRow) Scan(dest ...any) error {
	for i, value := range r.values {
		*dest[i].(*string) = value
	}
	return nil
}

func TestPublicAcceptedModelUsesRegisteredNameNotLegacyID(t *testing.T) {
	db := &acceptedModelFixture{
		publishedReviewDB: publishedReviewDB{row: publishedReviewRow{value: true}},
		registered:        "image-backup-01", legacy: "mdl-0123456789abcdef0123456789abcdef",
	}
	store := NewPublicStore(db)
	got, err := store.ResolveAcceptedModel(t.Context(), db.registered)
	if err != nil || got != (AcceptedModel{OfferingID: reviewedOfferingUUID, LegacyID: db.legacy, CallName: db.registered, UpscaleResolution: "720p"}) {
		t.Fatalf("registered alias must retain the old fingerprint ID: %+v, %v", got, err)
	}
	if !strings.Contains(db.rowSQL, "FROM public.model_public_call_names n JOIN public.model_offerings o ON o.id=n.offering_id") ||
		strings.Contains(db.rowSQL, "public_model_id=") || !strings.HasSuffix(db.rowSQL, "WHERE n.call_name=$1") {
		t.Fatalf("unexpected external lookup predicate: %s", db.rowSQL)
	}
	for _, input := range []string{db.legacy, reviewedOfferingUUID} {
		if _, err := store.ResolveAcceptedModel(t.Context(), input); !errors.Is(err, ErrPublicModelNotFound) {
			t.Fatalf("unregistered identifier accepted: %q, %v", input, err)
		}
	}
}

func TestXiaoxiaoOnlyAcceptedModelDoesNotFallBackToLegacy(t *testing.T) {
	if _, err := (PublicStore{}).XiaoxiaoOnly().ResolveAcceptedModel(t.Context(), "model"); !errors.Is(err, ErrCatalogStorage) {
		t.Fatalf("missing catalog allowed fallback: %v", err)
	}
	db := &acceptedModelFixture{publishedReviewDB: publishedReviewDB{row: publishedReviewRow{value: true}}, registered: "model", legacy: "model"}
	store := NewPublicStore(db).XiaoxiaoOnly()
	if _, err := store.ResolveAcceptedModel(t.Context(), db.registered); !errors.Is(err, ErrPublicModelNotFound) {
		t.Fatalf("legacy model accepted: %v", err)
	}
	db.scope = XiaoxiaoCatalogScope
	if got, err := store.ResolveAcceptedModel(t.Context(), db.registered); err != nil || got.OfferingID != reviewedOfferingUUID || got.UpscaleResolution != "" {
		t.Fatalf("Xiaoxiao model not correctly resolved: %+v %v", got, err)
	}
}

func (r offeringNameRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*dest[0].(*string) = r.value
	return nil
}

func TestResolveCallNameOfferingUsesExactRegisteredName(t *testing.T) {
	db := &exactOfferingNameDB{publishedReviewDB: publishedReviewDB{row: publishedReviewRow{value: true}}, offering: reviewedOfferingUUID}
	store := NewPublicStore(db)
	const name = "vendor-name-BACKUP-01"
	got, err := store.ResolveCallNameOffering(t.Context(), name)
	if err != nil || got != reviewedOfferingUUID || db.rowSQL != offeringIDByCallNameSQL || !reflect.DeepEqual(db.rowArgs, []any{name}) {
		t.Fatalf("exact lookup yielded %q, %v using %q %v", got, err, db.rowSQL, db.rowArgs)
	}
	db.lookupErr = pgx.ErrNoRows
	if _, err = store.ResolveCallNameOffering(t.Context(), reviewedOfferingUUID); !errors.Is(err, ErrPublicModelNotFound) {
		t.Fatalf("unregistered UUID was not rejected: %v", err)
	}
	if _, err = store.ResolveCallNameOffering(t.Context(), ""); !errors.Is(err, ErrPublicModelNotFound) || db.nameLookups != 2 {
		t.Fatalf("empty name reached storage: %v, %d", err, db.nameLookups)
	}
}

func TestFindPublicByOfferingUsesIndexedFilterAndPreservesACL(t *testing.T) {
	const modelID = "mdl-0123456789abcdef0123456789abcdef"
	const alias = "alias-backup-01"
	now := time.Now()
	rows := func() pgx.Rows {
		return &publishedReviewRows{values: [][]any{{reviewedOfferingUUID, modelID, "Public text model", "", "text", []byte(`{"temperature":1}`), "request", "two points", "2.000000", []byte(`{}`), now, []byte(`{}`), true, "", "upstream-model", []byte(nil), (*string)(nil)}}}
	}
	db := &publishedReviewDB{row: publishedReviewRow{value: true}, rows: rows()}
	store := NewPublicStore(db)
	if _, err := store.FindPublicByOffering(t.Context(), "key", nil, now, reviewedOfferingUUID); !errors.Is(err, ErrPublicModelNotFound) || db.querySQL != "" {
		t.Fatalf("unauthorized UUID should not query eligibility: %q %v", db.querySQL, err)
	}
	allow := map[string]bool{reviewedOfferingUUID: true}
	item, err := store.FindPublicByOffering(t.Context(), "key", allow, now, reviewedOfferingUUID)
	if err != nil || item.OfferingID != reviewedOfferingUUID || item.ID != modelID ||
		strings.Count(db.querySQL, publicOfferingIDFilter) != 1 || strings.Contains(db.querySQL, "UNION ALL") || !reflect.DeepEqual(db.queryArgs, []any{now, reviewedOfferingUUID}) {
		t.Fatalf("UUID filter must constrain the current configuration: %+v %v, args=%v, sql=%q", item, err, db.queryArgs, db.querySQL)
	}
	db.rows = rows()
	if _, err := store.FindPublicByCallName(t.Context(), "key", map[string]bool{"different": true}, now, alias); !errors.Is(err, ErrPublicModelNotFound) ||
		strings.Count(db.querySQL, publicCallNameFilter) != 1 || !reflect.DeepEqual(db.queryArgs, []any{now, alias}) {
		t.Fatalf("name resolution must not bypass the offering ACL: %v, args=%v, sql=%q", err, db.queryArgs, db.querySQL)
	}
	db.rows = &publishedReviewRows{}
	if _, err := store.FindPublicByCallName(t.Context(), "key", allow, now, modelID); !errors.Is(err, ErrPublicModelNotFound) ||
		strings.Contains(db.querySQL, "legacy.public_model_id") || !strings.Contains(publicCallNameFilter, "WHERE n.call_name=$2") {
		t.Fatalf("public detail must not fall back to legacy internal ID: %v", err)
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
